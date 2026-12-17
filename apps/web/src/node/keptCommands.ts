import {
  type CommandOutcome,
  Failure,
  newCommandId,
  type PendingCommand,
  type Remote,
  type RemoteState,
  Uncertain,
} from "@bowl42/keywire/state";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { newId, SendMessageSchema, type SentFile, type SentMessage } from "@vandra/app";
import { OUTBOX, transaction } from "./storage.ts";

// kept are the commands kept until the Node answers them, across restarts:
// what the user wrote, which is not to be lost to a Node out of reach.
const kept = new Set(["session.send"]);

// staleAfterMs is how old a kept command may be and still go without
// asking: one older waits for the user to send it or let it go.
export const staleAfterMs = 24 * 60 * 60 * 1000;

// A message the Node took stays shown as sent, in memory only, until the
// Node outcome arrives (settle), for at most takenForMs; at most maxTaken
// are kept so, the oldest let go first.
export const takenForMs = 60_000;
const maxTaken = 64;

// maxKeptFileBytes bounds the files kept in the browser's storage with
// messages yet to go, in all: a copy each, so that they outlast a reload.
// Files past it are held only by reference, never copied, and lost to a
// reload: their message then waits for the user to attach them again.
export const maxKeptFileBytes = 64 << 20;

// putWaitMs bounds a wait for storage to keep a command.
const putWaitMs = 5000;

// Upload waits, while it fails, from minUploadWaitMs doubling to
// maxUploadWaitMs, or until the client links again.
const minUploadWaitMs = 1000;
const maxUploadWaitMs = 30_000;
// maxUploadTries bounds the uploads of a file that fail while the Node is
// linked: past it, its message is shown failed, to be sent again.
export const maxUploadTries = 6;

// answerWaitMs bounds the wait for the Node's answer while it is linked,
// past the Node's own deadline for a command: one out of reach is waited
// for, one linked that does not answer has the message shown failed.
export const answerWaitMs = 45_000;

// A message the Node failed without running it, or whose outcome is
// unknown, goes again under its id, which the Node answers once, up to
// maxTries in all, waiting retryWaitMs doubling between.
export const maxTries = 3;
const retryWaitMs = 1000;

// failedCode answers a send that failed and is kept, shown with the
// messages unsent to be sent again or let go: the caller has nothing to
// restore. unansweredCode is why, when the Node did not answer in time.
export const failedCode = "failed";
export const unansweredCode = "unanswered";
// fullCode is why, when the Node did not answer in time while the page's
// connection to it held as many streams as it may.
export const fullCode = "full";

// Connection says whether the page's connection to the Node is full, and
// when that changes (Streams).
export interface Connection {
  readonly full: boolean;
  watch(f: (full: boolean) => void): () => void;
}

class Unanswered extends Error {
  readonly code = unansweredCode;
  constructor() {
    super("the Node did not answer in time");
  }
}

// again says whether a send that failed with err may go again under its
// id: the Node ran nothing (internal, timeout), or its outcome is unknown.
const again = (err: unknown) =>
  err instanceof Uncertain ||
  (err instanceof Failure && (err.code === "internal" || err.code === "timeout"));

// failure is the outcome a send that failed with err is kept with.
const failure = (err: unknown): { accepted: false; code: string; message: string } => {
  const code = err instanceof Uncertain ? "uncertain" : (err as { code?: unknown }).code;
  return {
    accepted: false,
    code: typeof code === "string" ? code : unansweredCode,
    message: err instanceof Error ? err.message : String(err),
  };
};

// MessageFile is a file of a message, where it sits in its text: uploaded
// as blob, or its data, still being uploaded as upload if it is.
export type MessageFile = { name: string; at: number } & (
  | { blob: string }
  | { data: Blob; upload?: Promise<string> }
);

// KeptFile is a file of a kept message: its blob once uploaded, its data
// until then if it is kept in storage, neither if it is held in memory.
interface KeptFile {
  name: string;
  at: number;
  blob?: string;
  data?: Blob;
}

// lostCode refuses a message whose file was held only in memory, before
// the page was loaded again; the refusal's message is the file's name.
const lostCode = "lost";

// Stored is a kept command as IndexedDB holds it, by its id in hex.
interface Stored extends PendingCommand {
  node: string;
  atMs: number;
  // rejected is why the Node refused it, sent again on its own, and
  // rejectedCode the refusal's code, if it had one.
  rejected?: string;
  rejectedCode?: string;
  // unanswered marks a refusal no answer of the Node's made: it goes
  // again under its id.
  unanswered?: true;
  // files, while any is yet to be uploaded, are its message's files, all
  // put in its payload once uploaded.
  files?: KeptFile[];
  // takenAtMs is when the Node took it, while it is shown until the
  // Node outcome arrives.
  takenAtMs?: number;
}

// Unsent is a message the Node has yet to take.
export interface Unsent {
  id: string;
  // sentId is the message's own id, as the Node keeps it on its queue
  // entry and turn.
  sentId: string;
  session: string;
  text: string;
  attachments: SentFile[];
  // waiting are its files yet to be uploaded, by name with their data.
  waiting: { name: string; data: Blob }[];
  atMs: number;
  // stale is kept too long to send without asking.
  stale: boolean;
  rejected?: string;
  // code is the refusal's, if it had one.
  code?: string;
  // unanswered is a send that failed without the Node's refusing it.
  unanswered?: true;
  // full is a send still going while the connection is full.
  full?: true;
  // taken is a message the Node took whose outcome has yet to arrive.
  taken: boolean;
}

// withdrawn is the outcome of a message let go before the Node answered.
const withdrawn: CommandOutcome = {
  accepted: false,
  code: "withdrawn",
  message: "withdrawn",
};

// sendPayload is a session.send's payload.
const sendPayload = (
  sessionId: string,
  text: string,
  attachments: SentFile[],
  steer: boolean,
  sentId: string,
) =>
  toBinary(
    SendMessageSchema,
    create(SendMessageSchema, { sessionId, text, attachments, steer, sentId }),
  );

const hex = (b: Uint8Array) => Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");

// sessionOf is the session s goes to, whose messages go in order.
const sessionOf = (s: Stored) => {
  try {
    return fromBinary(SendMessageSchema, s.payload).sessionId;
  } catch {
    return "";
  }
};

// KeptCommands submits a Node's commands through client, keeping the ones
// the user wrote in the browser until the Node answers them. Those kept
// from before go again, under the same ids, when started.
export class KeptCommands {
  readonly #node: string;
  readonly #client: Pick<Remote, "command" | "withdraw" | "resume" | "watchPending" | "watch">;
  readonly #now: () => number;
  readonly #upload: (data: Blob) => Promise<string>;
  // #memory are the files of kept messages held only here, by the
  // command's id and the file's place in it.
  readonly #memory = new Map<string, Map<number, Blob>>();
  // #uploading are the uploads of files already under way as they were
  // sent, by the command's id and the file's place in it.
  readonly #uploading = new Map<string, Map<number, Promise<string>>>();
  #closed = false;
  #expiry: ReturnType<typeof setTimeout> | undefined;
  // #waking end the waits between uploads, as closing does.
  readonly #waking = new Set<() => void>();
  readonly #unwatch: () => void;
  readonly #unwatchState: () => void;
  readonly #unwatchFull: () => void;
  readonly #connection: Connection | undefined;
  #state: RemoteState | undefined;
  readonly #held = new Map<string, Stored>();
  readonly #settled = new WeakSet<Stored>();
  #onChange: () => void = () => {};
  // #turns settle, by session, once the kept command sent last to it is
  // answered: a session's go one at a time, so the Node takes them in the
  // order written, and one held up holds up no other session's. A
  // session's is let go once its last is answered.
  readonly #turns = new Map<string, Promise<void>>();

  constructor(
    node: string,
    readonly sender: string,
    client: Pick<Remote, "command" | "withdraw" | "resume" | "watchPending" | "watch">,
    now: () => number = Date.now,
    upload: (data: Blob) => Promise<string> = () => Promise.reject(new Error("no uploads")),
    connection?: Connection,
  ) {
    this.#node = node;
    this.#connection = connection;
    this.#unwatchFull = connection?.watch(() => this.#onChange()) ?? (() => {});
    this.#client = client;
    this.#now = now;
    this.#upload = upload;
    // Returning the write keeps keywire from sending before the epoch is stored.
    this.#unwatch = client.watchPending(async (pending) => {
      for (const p of pending) {
        const s = this.#held.get(hex(p.id));
        if (!s) continue;
        Object.assign(s, p);
        await this.#put(s);
      }
    });
    this.#unwatchState = client.watch((state) => {
      this.#state = state;
    });
  }

  // start sends again what was kept for this Node, but the stale; onChange
  // hears of every change to what is unsent from then on.
  async start(onChange: () => void): Promise<void> {
    this.#onChange = onChange;
    let stored: Stored[] = [];
    try {
      stored = (await transaction([OUTBOX], "readonly", (tx) =>
        tx.objectStore(OUTBOX).getAll(),
      )) as Stored[];
    } catch {
      // Storage this browser will not open: nothing kept.
    }
    for (const s of stored) {
      if (s.node !== this.#node || this.#held.has(hex(s.id))) continue;
      this.#held.set(hex(s.id), s);
      if (!s.rejected && this.#now() - s.atMs < staleAfterMs)
        void this.#submit(s, false).catch(() => {});
    }
    this.#onChange();
  }

  // command submits a command, keeping it first if the user wrote it.
  // Unless heard, a refusal is not only answered but kept, to say why.
  command(
    name: string,
    payload: Uint8Array = new Uint8Array(0),
    heard = true,
  ): Promise<CommandOutcome> {
    if (!kept.has(name)) return this.#client.command(name, payload);
    const atMs = this.#now();
    const s: Stored = {
      node: this.#node,
      name,
      payload: payload.slice(),
      id: newCommandId(),
      sinceMs: atMs,
      atMs,
    };
    this.#held.set(hex(s.id), s);
    void this.#put(s);
    this.#onChange();
    return this.#submit(s, heard);
  }

  // sendMessage sends text to session with files, some perhaps yet to be
  // uploaded: kept with it, they are uploaded first, in order, and it goes
  // once they all are. Those past maxKeptFileBytes are held only in memory.
  sendMessage(
    sessionId: string,
    text: string,
    files: MessageFile[],
    steer = false,
    heard = true,
  ): Promise<CommandOutcome> {
    const sentId = newId();
    const message = (attachments: SentFile[]) =>
      sendPayload(sessionId, text, attachments, steer, sentId);
    const uploaded = files.flatMap((f) =>
      "blob" in f ? [{ blob: f.blob, name: f.name, at: f.at }] : [],
    );
    if (uploaded.length === files.length)
      return this.command("session.send", message(uploaded), heard);
    let keeping = 0;
    for (const s of this.#held.values())
      for (const f of s.files ?? []) keeping += f.data?.size ?? 0;
    const memory = new Map<number, Blob>();
    const atMs = this.#now();
    const s: Stored = {
      node: this.#node,
      name: "session.send",
      payload: message([]),
      id: newCommandId(),
      sinceMs: atMs,
      atMs,
      files: files.map((f, i) => {
        if ("blob" in f) return { name: f.name, at: f.at, blob: f.blob };
        if (keeping + f.data.size > maxKeptFileBytes) {
          memory.set(i, f.data);
          return { name: f.name, at: f.at };
        }
        keeping += f.data.size;
        return { name: f.name, at: f.at, data: f.data };
      }),
    };
    if (memory.size) this.#memory.set(hex(s.id), memory);
    const uploading = new Map<number, Promise<string>>();
    files.forEach((f, i) => {
      if ("upload" in f && f.upload) uploading.set(i, f.upload);
    });
    this.#uploading.set(hex(s.id), uploading);
    this.#held.set(hex(s.id), s);
    void this.#put(s);
    this.#onChange();
    return this.#submit(s, heard);
  }

  close(): void {
    this.#closed = true;
    clearTimeout(this.#expiry);
    this.#unwatch();
    this.#unwatchState();
    this.#unwatchFull();
    for (const wake of [...this.#waking]) wake();
  }

  // unsent are the messages the Node has yet to take, oldest first.
  unsent(): Unsent[] {
    const now = this.#now();
    const full = this.#connection?.full ?? false;
    this.#expire();
    return [...this.#held.values()]
      .flatMap((s) => {
        if (this.#settled.has(s)) return [];
        let m: ReturnType<typeof fromBinary<typeof SendMessageSchema>>;
        try {
          m = fromBinary(SendMessageSchema, s.payload);
        } catch {
          return [];
        }
        const files = s.files ?? [];
        const memory = this.#memory.get(hex(s.id));
        return [
          {
            id: hex(s.id),
            sentId: m.sentId,
            session: m.sessionId,
            text: m.text,
            attachments: [
              ...m.attachments.map(({ blob, name }) => ({ blob, name })),
              ...files.flatMap(({ blob, name }) => (blob ? [{ blob, name }] : [])),
            ],
            waiting: files.flatMap(({ data, name }, i) => {
              const held = data ?? memory?.get(i);
              return held ? [{ name, data: held }] : [];
            }),
            atMs: s.atMs,
            stale: s.takenAtMs === undefined && now - s.atMs >= staleAfterMs,
            ...(s.rejected ? { rejected: s.rejected } : {}),
            ...(s.rejectedCode ? { code: s.rejectedCode } : {}),
            ...(s.unanswered ? { unanswered: true as const } : {}),
            ...(full && s.rejected === undefined && s.takenAtMs === undefined
              ? { full: true as const }
              : {}),
            taken: s.takenAtMs !== undefined,
          },
        ];
      })
      .sort((a, b) => a.atMs - b.atMs);
  }

  // Durable Node outcomes own queue edits, removal and steering from any
  // device, even when this client never observed the queue entry.
  settle(session: string, sent: readonly SentMessage[]): void {
    const settled = new Set(sent.filter((m) => m.sender === this.sender).map((m) => m.sentId));
    let changed = false;
    for (const [key, s] of this.#held) {
      const { sessionId, sentId } = fromBinary(SendMessageSchema, s.payload);
      if (sessionId === session && settled.has(sentId)) {
        if (!this.#settled.has(s)) changed = true;
        this.#settled.add(s);
        if (s.takenAtMs === undefined) continue;
        this.#held.delete(key);
        changed = true;
      }
    }
    if (changed) {
      this.#expire();
      this.#onChange();
    }
  }

  // remove stops sending a message and lets it go. One already on its way
  // may still reach the Node.
  remove(id: string): void {
    const s = this.#held.get(id);
    if (!s) return;
    this.#held.delete(id);
    if (s.takenAtMs !== undefined) {
      this.#expire();
      this.#onChange();
      return;
    }
    this.#uploading.delete(id);
    this.#memory.delete(id);
    this.#client.withdraw(s.id);
    void this.#delete(id);
    this.#onChange();
  }

  // send sends a stale, failed or refused message now: a refused one as a
  // new command, as the Node keeps its answer to the old; a failed one
  // under its id, so that it goes once if it went already, but as new to
  // keywire, whose outcome window it may have outlived.
  send(id: string): void {
    const s = this.#held.get(id);
    if (!s || s.takenAtMs !== undefined) return;
    const { rejected, rejectedCode: _, unanswered, ...rest } = s;
    const renew = rejected !== undefined && !unanswered;
    const again: Stored = {
      ...rest,
      atMs: this.#now(),
      ...(renew ? { id: newCommandId(), sinceMs: this.#now() } : {}),
    };
    if (rejected !== undefined) delete again.epoch;
    if (renew) {
      this.#held.delete(id);
      void this.#delete(id);
      const memory = this.#memory.get(id);
      this.#memory.delete(id);
      if (memory) this.#memory.set(hex(again.id), memory);
    }
    this.#held.set(hex(again.id), again);
    void this.#put(again);
    this.#onChange();
    void this.#submit(again, false).catch(() => {});
  }

  // #submit sends s and settles it by the Node's answer: taken, it goes;
  // refused, it goes too if one waits to hear so, or else stays to say
  // why. Failed, it stays too, shown failed, and is told failedCode.
  // Unanswered as the client closes, it stays for next time. One removed
  // before the Node answers is told withdrawn.
  async #submit(s: Stored, heard: boolean): Promise<CommandOutcome> {
    const key = hex(s.id);
    const session = sessionOf(s);
    const before = this.#turns.get(session);
    const { promise: answered, resolve: next } = Promise.withResolvers<void>();
    this.#turns.set(session, answered);
    let out: CommandOutcome;
    try {
      await before;
      if (this.#held.get(key) !== s) return withdrawn;
      await this.#put(s);
      if (this.#held.get(key) !== s) return withdrawn;
      const refused = s.files && (await this.#uploadFiles(s));
      // Closed before its files are uploaded, it stays for next time.
      if (this.#held.get(key) !== s || this.#closed) return withdrawn;
      out = refused || (await this.#answer(s));
    } catch (err) {
      if (this.#held.get(key) !== s || this.#closed) return withdrawn;
      const failed = failure(err);
      if (err instanceof Unanswered && this.#connection?.full) {
        failed.code = fullCode;
        failed.message = "the connection to the Node is full";
      }
      s.rejected = failed.message;
      s.rejectedCode = failed.code;
      s.unanswered = true;
      void this.#put(s);
      this.#onChange();
      return { accepted: false, code: failedCode, message: failed.message };
    } finally {
      if (this.#turns.get(session) === answered) this.#turns.delete(session);
      next();
    }
    if (this.#held.get(key) !== s) return out;
    if (out.accepted) this.#memory.delete(key);
    if (out.accepted && this.#waitsForOutcome(s)) {
      void this.#delete(key);
      this.#take(key, s);
    } else if (out.accepted || heard) {
      this.#held.delete(key);
      this.#memory.delete(key);
      void this.#delete(key);
    } else {
      s.rejected = out.message;
      if (out.code) s.rejectedCode = out.code;
      void this.#put(s);
    }
    this.#onChange();
    return out;
  }

  // #answer sends s and waits for the Node's answer: again, under its id,
  // while the Node may answer otherwise, up to maxTries.
  async #answer(s: Stored): Promise<CommandOutcome> {
    const key = hex(s.id);
    for (let tried = 1; ; tried++) {
      try {
        return await this.#answered(s);
      } catch (err) {
        if (tried >= maxTries || !again(err)) throw err;
        await this.#linkedOr(retryWaitMs * 2 ** (tried - 1));
        if (this.#closed || this.#held.get(key) !== s) throw err;
      }
    }
  }

  // #answered sends s once, failing Unanswered if the Node, linked, does
  // not answer within answerWaitMs of time linked, summed over links; one
  // out of reach is waited for.
  async #answered(s: Stored): Promise<CommandOutcome> {
    const abort = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    let left = answerWaitMs;
    let since: number | undefined;
    const unwatch = this.#client.watch((state) => {
      clearTimeout(timer);
      if (since !== undefined) left -= performance.now() - since;
      since = undefined;
      if (state !== "connected") return;
      since = performance.now();
      timer = setTimeout(() => abort.abort(new Unanswered()), Math.max(0, left));
    });
    try {
      return await this.#client.resume(s, { signal: abort.signal });
    } catch (err) {
      // Aborted once sent, keywire says its outcome is unknown.
      throw abort.signal.aborted ? abort.signal.reason : err;
    } finally {
      clearTimeout(timer);
      unwatch();
    }
  }

  // Accepted copies wait for a durable Node outcome, including steers
  // whose transient queue entry may never reach this client.
  #waitsForOutcome(s: Stored): boolean {
    if (this.#settled.has(s)) return false;
    try {
      const m = fromBinary(SendMessageSchema, s.payload);
      return m.sentId !== "";
    } catch {
      return false;
    }
  }

  // #take keeps s, taken, in memory, within maxTaken.
  #take(key: string, s: Stored) {
    s.takenAtMs = this.#now();
    // Last in, so the oldest taken are let go first.
    this.#held.delete(key);
    this.#held.set(key, s);
    const taken = [...this.#held].filter(([, t]) => t.takenAtMs !== undefined);
    for (const [old] of taken.slice(0, Math.max(0, taken.length - maxTaken)))
      this.#held.delete(old);
    this.#expire();
  }

  // One timer expires the bounded set, without holding copies already settled.
  #expire(): void {
    clearTimeout(this.#expiry);
    this.#expiry = undefined;
    if (this.#closed) return;
    const now = this.#now();
    let next = Infinity;
    for (const [key, s] of this.#held) {
      if (s.takenAtMs === undefined) continue;
      const until = s.takenAtMs + takenForMs;
      if (until <= now) this.#held.delete(key);
      else next = Math.min(next, until);
    }
    if (next !== Infinity)
      this.#expiry = setTimeout(
        () => {
          this.#expire();
          this.#onChange();
        },
        Math.max(0, next - now),
      );
  }

  // #uploadFiles uploads s's files yet to be, one at a time, and puts
  // them all in its payload. A failed upload is tried again, unless the
  // Node said the file is too large or its disk full, or the file was
  // held in memory before a reload: that refuses the message. Failing
  // maxUploadTries times while linked, it throws, so the message fails. It
  // gives up once s is let go or the commands close.
  async #uploadFiles(s: Stored): Promise<CommandOutcome | undefined> {
    const key = hex(s.id);
    const files = s.files ?? [];
    for (const [i, f] of files.entries()) {
      if (f.blob !== undefined) continue;
      let upload = this.#uploading.get(key)?.get(i);
      const data = f.data ?? this.#memory.get(key)?.get(i);
      if (!data) return { accepted: false, code: lostCode, message: f.name };
      let wait = minUploadWaitMs;
      let failed = 0;
      for (;;) {
        if (this.#closed || this.#held.get(key) !== s) return undefined;
        try {
          f.blob = await (upload ?? this.#upload(data));
          delete f.data;
          this.#memory.get(key)?.delete(i);
          await this.#put(s);
          this.#onChange();
          break;
        } catch (err) {
          upload = undefined;
          const code = (err as { code?: string }).code;
          if (code === "too_large" || code === "full")
            return { accepted: false, code, message: (err as Error).message };
          // Failing while linked, it is given up in time, to be sent again.
          if (this.#state === "connected" && ++failed >= maxUploadTries) throw err;
          await this.#linkedOr(wait);
          wait = Math.min(wait * 2, maxUploadWaitMs);
        }
      }
    }
    this.#uploading.delete(key);
    const { sessionId, text, steer, sentId } = fromBinary(SendMessageSchema, s.payload);
    const attachments = files.map((f) => ({ blob: f.blob!, name: f.name, at: f.at }));
    s.payload = sendPayload(sessionId, text, attachments, steer, sentId);
    delete s.files;
    await this.#put(s);
    return undefined;
  }

  // #linkedOr waits ms, or until the client is linked again after it was
  // not.
  #linkedOr(ms: number): Promise<void> {
    return new Promise((resolve) => {
      let unwatch = () => {};
      let was: string | undefined;
      const done = () => {
        clearTimeout(timer);
        unwatch();
        this.#waking.delete(done);
        resolve();
      };
      this.#waking.add(done);
      const timer = setTimeout(done, ms);
      // Told the state as it is at once, and of each change after.
      unwatch = this.#client.watch((state) => {
        if (was !== undefined && was !== "connected" && state === "connected") done();
        was = state;
      });
    });
  }

  // #put keeps s in storage, waiting at most putWaitMs: keywire holds a
  // command until it is kept, so storage that hangs must not hold it.
  async #put(s: Stored) {
    if (this.#held.get(hex(s.id)) !== s || s.takenAtMs !== undefined) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    try {
      await Promise.race([
        transaction([OUTBOX], "readwrite", (tx) => tx.objectStore(OUTBOX).put(s, hex(s.id))),
        new Promise((resolve) => {
          timer = setTimeout(resolve, putWaitMs);
        }),
      ]);
    } catch {
      // Held in memory still; kept again at its next change.
    } finally {
      clearTimeout(timer);
    }
  }

  async #delete(key: string) {
    try {
      await transaction([OUTBOX], "readwrite", (tx) => tx.objectStore(OUTBOX).delete(key));
    } catch {
      // Sent again next time, and taken once.
    }
  }
}
