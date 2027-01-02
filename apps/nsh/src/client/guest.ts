import type { LogSubscription, Mirror } from "@openvandra/keywire/state";
import {
  decodeItem,
  decodeRequest,
  decodeTurn,
  findFiles,
  type Item,
  type QueuedMessage,
  type Request,
  type SentFile,
  type Shared,
  type Turn,
} from "@vandra/app";
import { canEditQueued } from "../queue-message.ts";
import {
  canAnswerGuest,
  canStopGuest,
  guestActions,
  guestCommands,
  guestQueries,
  guestSession,
  ownsGuest,
  shareId,
} from "../shared/guestModel.ts";
import type { QuestionResponse } from "../views/questionAnswers.ts";
import { CommandTracker } from "./device-commands.ts";
import {
  type Attached,
  FileDownload,
  GUEST_FILES,
  guestBlobPrefix,
  guestDownloadName,
  validateFiles,
} from "./files.ts";
import { GuestConnection, type GuestIdentity } from "./guest-connection.ts";
import { itemStartsTurn } from "./history-fill.ts";
import { TranscriptMedia } from "./media.ts";
import { fitsTitle } from "./session-actions.ts";
import {
  CancelledError,
  READ_TIMEOUT_MS,
  readWithin,
  withinControl,
  withSignal,
} from "./timeout.ts";
import { LiveHandoff, Transcript } from "./transcript.ts";
import { collectTranscriptImages } from "./transcript-images.ts";

export class NativeGuest {
  readonly connection: GuestConnection;
  transcript = new Transcript();
  requests: Request[] = [];
  turns: Turn[] = [];
  live: Item[] = [];
  readonly #handoff = new LiveHandoff();
  get syncing() {
    return this.#handoff.syncing;
  }
  error = "";
  #listeners = new Set<() => void>();
  #mirrors: Mirror[] = [];
  #turnsMirror?: Mirror;
  #log?: LogSubscription;
  media?: TranscriptMedia;
  #dismissImage?: () => void;
  #download?: FileDownload;
  #unwatch: () => void;
  #closed = false;
  #uploading = false;
  #uploadAbort?: AbortController;
  #queueDraft?: QueuedMessage;
  #draftFiles: SentFile[] = [];
  readonly commands = new CommandTracker<
    | "send"
    | "stop"
    | "answer"
    | "queue"
    | "manage"
    | "rename"
    | "model"
    | "permission"
    | "compact"
    | "archive"
  >(() => this.#changed());
  constructor(
    readonly shared: Shared,
    readonly identity: GuestIdentity,
  ) {
    const hasLive = shared.grant?.scope?.kind.case !== "snapshot";
    this.#handoff.restart(hasLive);
    this.connection = new GuestConnection(shared, identity);
    this.#unwatch = this.connection.subscribe(() => {
      if (this.connection.snapshot().state === "ended") {
        this.live = this.#handoff.clear();
        this.#download?.close();
        this.#download = undefined;
        this.#releaseImages();
      } else {
        if (!this.#log && this.connection.client && !this.#closed) this.#attach();
        this.media?.setConnected(this.connected);
        if (!this.connected) this.#handoff.restart(hasLive);
      }
      if (!this.connected) {
        this.transcript.cancelLoad();
        this.#uploadAbort?.abort();
      }
      this.#changed();
    });
  }
  get id() {
    return shareId(this.shared.id);
  }
  get view() {
    return this.connection.snapshot().view;
  }
  get connected() {
    return this.connection.snapshot().state === "connected";
  }
  get turnsReady() {
    return this.#turnsMirror?.synced === true;
  }
  get items() {
    return this.transcript.items(this.live);
  }
  get state() {
    return this.commands.snapshot(this.id);
  }
  watch(changed: () => void) {
    this.#listeners.add(changed);
    changed();
    return () => {
      this.#listeners.delete(changed);
    };
  }
  // The guest connection can outlive its page to resolve pending commands.
  // Re-entering the page gets a fresh image cache, never the old decoded data.
  watchImages(dismiss: () => void) {
    if (this.#closed || this.connection.snapshot().state === "ended") return () => {};
    this.#dismissImage = dismiss;
    if (!this.media && this.connection.client) {
      this.media = new TranscriptMedia(this.connection.client);
      this.media.setConnected(this.connected);
      this.#changed();
    }
    return () => {
      if (this.#dismissImage === dismiss) this.#releaseImages();
    };
  }
  #releaseImages() {
    this.media?.close();
    this.media = undefined;
    this.#dismissImage?.();
    this.#dismissImage = undefined;
  }
  #changed() {
    if (this.#closed) return;
    const attachments = this.transcript.attachments(this.turns);
    this.media?.setImages(
      collectTranscriptImages(this.items, [], attachments, {
        includeShown: false,
        requiredPrefix: guestBlobPrefix(this.id),
      }),
    );
    for (const listener of this.#listeners) listener();
  }
  #attach() {
    const remote = this.connection.client!;
    const namespace = `share/${this.id}`;
    this.media = new TranscriptMedia(remote);
    this.#download?.close();
    this.#download = new FileDownload(remote);
    const live = this.#handoff;
    const ended = () => this.#closed || this.connection.snapshot().state === "ended";
    const refresh = () => {
      this.live = live.visible(this.live);
      this.#changed();
    };
    let replacement: Transcript | undefined;
    this.#log = remote.log(
      `${namespace}/transcript`,
      {
        reset: (base, epoch) => {
          if (ended()) return;
          replacement = this.transcript.replacement(base, epoch);
          live.historyPending = true;
          refresh();
        },
        entries: (offset, entries, synced) => {
          if (ended()) return;
          try {
            (replacement ?? this.transcript).append(offset, entries);
            if (synced && replacement) {
              this.transcript = replacement;
              replacement = undefined;
            }
            live.historyPending = !synced;
          } catch (cause) {
            live.historyPending = true;
            this.error = String(cause);
          }
          refresh();
        },
      },
      { tail: 100 },
    );
    const watch = <T>(
      name: string,
      decode: (data: Uint8Array) => T,
      publish: (rows: T[], synced: boolean) => void,
    ) => {
      const mirror = remote.mirror(`${namespace}/${name}`, () => {
        if (ended()) return;
        try {
          publish(
            Array.from(mirror.rows(), (row) => decode(row.data)),
            mirror.synced,
          );
        } catch (cause) {
          this.error = String(cause);
        }
        refresh();
      });
      this.#mirrors.push(mirror);
      return mirror;
    };
    watch("requests", decodeRequest, (rows) => {
      this.requests = rows;
    });
    this.#turnsMirror = watch("turns", decodeTurn, (rows) => {
      this.turns = rows;
    });
    if (live.livePending)
      watch("live", decodeItem, (rows, synced) => {
        live.livePending = !synced;
        live.incoming = rows;
      });
  }
  get asks() {
    const view = this.view;
    if (!view) return [];
    return this.requests.filter((request) =>
      canAnswerGuest(
        view.level,
        request,
        ownsGuest(
          request.guest,
          this.shared.id,
          this.identity.network,
          this.identity.keypair.publicKey,
        ),
      ),
    );
  }
  get stoppable() {
    return !!this.view && this.view.running && canStopGuest(this.view.level, this.view.ownTurn);
  }
  #command() {
    const view = this.view;
    const remote = this.connection.client;
    if (!view || !remote || !this.connected) throw new Error("Connect to the sharing Node first.");
    return {
      commands: guestCommands(remote, this.shared.id, view.level),
      session: guestSession(view, this.shared.grant!),
    };
  }
  get uploading() {
    return this.#uploading;
  }
  cancelUpload() {
    this.#uploadAbort?.abort(new CancelledError("Attachment upload cancelled."));
  }
  async send(
    text: string,
    steer: boolean,
    files: Attached[] = [],
    kept: number[] = [],
    opts?: {
      signal?: AbortSignal;
      uploadTimeoutMs?: number;
      sendTimeoutMs?: number;
      onAccepted?: () => void;
    },
  ) {
    // Stale action handlers must fail before uploading or admitting a write.
    // Ordinary messages may contain any text, including a choice label.
    if (opts && ("sentId" in opts || "cardKey" in opts || "cardReply" in opts))
      throw new Error("Shared cards are read-only.");
    validateFiles(files, GUEST_FILES);
    if (
      files.length + kept.length > GUEST_FILES.files ||
      new Set(kept).size !== kept.length ||
      kept.some((i) => !this.#draftFiles[i])
    )
      throw new Error("Queued attachments are no longer available.");
    if (
      (!text.trim() && !files.length && !kept.length) ||
      new TextEncoder().encode(text).length > 64 * 1024
    )
      throw new Error("Messages must contain at most 64 KiB of text.");
    if (this.#uploading) throw new Error("A message is already uploading.");
    if (["pending", "uncertain"].includes(this.state.get("send")?.phase ?? ""))
      throw new Error("This command has not been reconciled with the Node.");
    const sentText = text.trim() === "" ? "" : text;
    const { session } = this.#command();
    const remote = this.connection.client!;
    const level = this.view!.level;
    const attachments = kept.map((i) => ({
      blob: this.#draftFiles[i].blob,
      name: this.#draftFiles[i].name,
    }));

    // Phase 1: Upload attachments outside CommandTracker so slow uploads are not
    // cut off by the short command timeout and cancelled/timed-out uploads never
    // send the message or leave an uncertain command slot.
    if (files.length > 0) {
      const uploadAbort = new AbortController();
      this.#uploadAbort = uploadAbort;
      this.#uploading = true;
      this.#changed();
      const onCallerAbort = () => uploadAbort.abort(opts?.signal?.reason);
      if (opts?.signal) {
        if (opts.signal.aborted) onCallerAbort();
        else opts.signal.addEventListener("abort", onCallerAbort, { once: true });
      }
      try {
        for (const file of files) {
          if (uploadAbort.signal.aborted)
            throw uploadAbort.signal.reason instanceof Error
              ? uploadAbort.signal.reason
              : new CancelledError("Attachment upload cancelled.");
          const blob = await withinControl(
            (_, sig) => guestCommands(withSignal(remote, sig), this.shared.id, level).upload(file),
            {
              ms: opts?.uploadTimeoutMs ?? 0,
              signal: uploadAbort.signal,
              timeoutMessage: "Uploading the attachment timed out. Review and send again.",
              cancelMessage: "Attachment upload cancelled.",
            },
          ).result;
          if (uploadAbort.signal.aborted)
            throw uploadAbort.signal.reason instanceof Error
              ? uploadAbort.signal.reason
              : new CancelledError("Attachment upload cancelled.");
          if (this.#closed || !this.connected || this.connection.client !== remote)
            throw new Error("The sharing connection changed during upload. Review and send again.");
          attachments.push({ blob, name: file.name });
        }
      } finally {
        opts?.signal?.removeEventListener("abort", onCallerAbort);
        if (this.#uploadAbort === uploadAbort) this.#uploadAbort = undefined;
        this.#uploading = false;
        if (!this.#closed) this.#changed();
      }
    }

    // Check cancellation and connection state right before submitting the command.
    if (opts?.signal?.aborted)
      throw opts.signal.reason instanceof Error
        ? opts.signal.reason
        : new CancelledError("The request was cancelled.");
    if (this.#closed || !this.connected || this.connection.client !== remote)
      throw new Error("The sharing connection changed during upload. Review and send again.");

    // Phase 2: Submit the send command bound to the real wire Remote and signal.
    await this.commands.run(
      this.id,
      "send",
      "send",
      (sig) => {
        if (sig.aborted) throw new CancelledError("The request was cancelled.");
        return guestCommands(withSignal(remote, sig), this.shared.id, level).send(
          session.id,
          sentText,
          attachments,
          steer,
        );
      },
      {
        remote,
        signal: opts?.signal,
        timeoutMs: opts?.sendTimeoutMs,
        onAccepted: opts?.onAccepted,
      },
    );
  }
  #manage() {
    const held = this.#command();
    if (!guestActions(this.view!.level).manage || !this.view?.session)
      throw new Error("Manage access is required for this action.");
    return held;
  }
  findFiles(text: string) {
    const { session } = this.#manage();
    if (text.length > 256) throw new Error("File query exceeds the limit.");
    const remote = this.connection.client!;
    return readWithin(
      (sig) =>
        findFiles(
          withSignal(guestQueries(remote, this.shared.id, this.view!.level), sig),
          { sessionId: session.id },
          text,
          30,
        ),
      { ms: READ_TIMEOUT_MS },
    );
  }
  rename(typed: string) {
    const { session } = this.#manage();
    const title = typed.trim();
    if (!fitsTitle(title))
      throw new Error("Enter a non-empty title within the Node's title limit.");
    const remote = this.connection.client!;
    return this.commands.run(
      this.id,
      "manage",
      "rename",
      (sig) =>
        guestCommands(withSignal(remote, sig), this.shared.id, this.view!.level).rename(
          session.id,
          title,
        ),
      { remote },
    );
  }
  setModel(choice: { provider: string; model: string; effort: string }) {
    const { session } = this.#manage();
    const remote = this.connection.client!;
    return this.commands.run(
      this.id,
      "manage",
      "model",
      (sig) =>
        guestCommands(withSignal(remote, sig), this.shared.id, this.view!.level).setModel(
          session.id,
          choice,
        ),
      { remote },
    );
  }
  setPermission(level: string) {
    const { session } = this.#manage();
    if (!this.view?.agent?.permissions.some((item) => item.id === level))
      throw new Error("This permission level is unavailable.");
    const remote = this.connection.client!;
    return this.commands.run(
      this.id,
      "manage",
      "permission",
      (sig) =>
        guestCommands(withSignal(remote, sig), this.shared.id, this.view!.level).setPermission(
          session.id,
          level,
          session.permissionRevision,
        ),
      { remote },
    );
  }
  compact() {
    const { session } = this.#manage();
    if (!this.view?.agent?.compact) throw new Error("This agent cannot compact conversations.");
    const remote = this.connection.client!;
    // Compact is a slow operation: do not cut it off with a short timeout.
    return this.commands.run(
      this.id,
      "manage",
      "compact",
      (sig) =>
        guestCommands(withSignal(remote, sig), this.shared.id, this.view!.level).compact(
          session.id,
        ),
      { remote, timeoutMs: 300_000 },
    );
  }
  archive() {
    const { session } = this.#manage();
    if (this.view?.running) throw new Error("Stop the conversation before archiving it.");
    const remote = this.connection.client!;
    return this.commands.run(
      this.id,
      "manage",
      "archive",
      (sig) =>
        guestCommands(withSignal(remote, sig), this.shared.id, this.view!.level).archive(
          session.id,
        ),
      { remote },
    );
  }
  async editBack(id: bigint) {
    if (["pending", "uncertain"].includes(this.state.get("queue")?.phase ?? ""))
      throw new Error("Check the pending queue command first.");
    const entry = this.view?.queued.find((entry) => entry.id === id && canEditQueued(entry));
    if (!entry || entry.attachments.length > 4)
      throw new Error("This queued message cannot be restored.");
    this.#queueDraft = entry;
    try {
      await this.unqueue(id);
    } catch (cause) {
      if (this.state.get("queue")?.phase !== "uncertain") this.#queueDraft = undefined;
      throw cause;
    }
  }
  get restoringQueue() {
    return (
      !!this.#queueDraft && ["pending", "uncertain"].includes(this.state.get("queue")?.phase ?? "")
    );
  }
  takeQueueDraft() {
    if (!this.#queueDraft) return;
    const phase = this.state.get("queue")?.phase;
    if (phase === "pending" || phase === "uncertain") return;
    const entry = this.#queueDraft;
    this.#queueDraft = undefined;
    // A rejected or abandoned removal must not load on the next queue action.
    if (phase !== "accepted") return;
    this.#draftFiles = entry.attachments;
    return entry;
  }
  unqueue(id: bigint, run = false) {
    const { session } = this.#command();
    if (!this.view?.queued?.some((entry) => entry.id === id))
      return Promise.reject(new Error("This queued message is unavailable."));
    if (run && this.view.running && !this.stoppable)
      return Promise.reject(new Error("This guest cannot steer the current turn."));
    const remote = this.connection.client!;
    const level = this.view.level;
    return this.commands.run(
      this.id,
      "queue",
      "queue",
      (sig) =>
        guestCommands(withSignal(remote, sig), this.shared.id, level).unqueue(session.id, id, run),
      { remote },
    );
  }
  editQueued(id: bigint, text: string) {
    const { session } = this.#command();
    if (!this.view?.queued?.some((entry) => entry.id === id && canEditQueued(entry)))
      return Promise.reject(new Error("This queued message cannot be edited."));
    if (!text.trim() || new TextEncoder().encode(text).length > 64 * 1024)
      return Promise.reject(new Error("Messages must contain at most 64 KiB of text."));
    const remote = this.connection.client!;
    const level = this.view.level;
    return this.commands.run(
      this.id,
      "queue",
      "queue",
      (sig) =>
        guestCommands(withSignal(remote, sig), this.shared.id, level).editQueued(
          session.id,
          id,
          text,
        ),
      { remote },
    );
  }
  stop() {
    if (!this.stoppable)
      return Promise.reject(new Error("This guest cannot stop the current turn."));
    const { session } = this.#command();
    const remote = this.connection.client!;
    const level = this.view!.level;
    return this.commands.run(
      this.id,
      "stop",
      "stop",
      (sig) => guestCommands(withSignal(remote, sig), this.shared.id, level).cancel(session.id),
      { remote },
    );
  }
  answer(id: string, option: string) {
    if (!this.asks.some((request) => request.id === id))
      return Promise.reject(new Error("This request is unavailable."));
    this.#command();
    const remote = this.connection.client!;
    const level = this.view!.level;
    return this.commands.run(
      this.id,
      id,
      "answer",
      (sig) => guestCommands(withSignal(remote, sig), this.shared.id, level).answer(id, option),
      { remote },
    );
  }
  answerQuestions(id: string, answers: QuestionResponse[]) {
    if (!this.asks.some((request) => request.id === id && request.kind.case === "questions"))
      return Promise.reject(new Error("This request is unavailable."));
    this.#command();
    const remote = this.connection.client!;
    const level = this.view!.level;
    return this.commands.run(
      this.id,
      id,
      "answer",
      (sig) =>
        guestCommands(withSignal(remote, sig), this.shared.id, level).answerQuestions(id, answers),
      { remote },
    );
  }
  async download(blob: string, signal?: AbortSignal) {
    if (this.#closed || this.connection.snapshot().state === "ended")
      throw new Error("This shared conversation has ended.");
    const name = guestDownloadName(
      this.items,
      Object.values(this.transcript.attachments(this.turns)).flat(),
      this.id,
      blob,
    );
    if (!this.#download || !this.connected) throw new Error("Connect to the sharing Node first.");
    return { name, data: await this.#download.read(blob, { signal }) };
  }
  check(key: string) {
    if (!this.connection.client || !this.connected)
      return Promise.reject(new Error("Connect to the sharing Node first."));
    return this.commands.check(this.id, key, this.connection.client);
  }
  abandon(key: string) {
    return this.commands.abandon(this.id, key);
  }
  async earlier(): Promise<boolean> {
    const remote = this.connection.client;
    if (
      this.#closed ||
      !remote ||
      !this.connected ||
      this.transcript.loading ||
      !this.transcript.more
    )
      return false;
    const epoch = this.transcript.epoch;
    const work = this.transcript.earlier(
      (reqEpoch, before, limit) =>
        remote.readLog(`share/${this.id}/transcript`, reqEpoch, before, limit),
      (item, offset) => itemStartsTurn(item, offset, this.turns, epoch),
    );
    this.#changed();
    try {
      const loaded = await work;
      return !this.#closed && this.connected && this.connection.client === remote && loaded;
    } catch (cause) {
      if (!this.#closed && this.connected && this.connection.client === remote)
        this.error = String(cause);
      return false;
    } finally {
      if (!this.#closed) this.#changed();
    }
  }
  close() {
    this.#closed = true;
    this.live = this.#handoff.clear();
    this.#uploadAbort?.abort();
    this.transcript.cancelLoad();
    this.#unwatch();
    this.#log?.close();
    for (const mirror of this.#mirrors) mirror.close();
    this.#releaseImages();
    this.#download?.close();
    this.connection.close();
    this.#listeners.clear();
  }
}
