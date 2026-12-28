import { Uncertain } from "@openvandra/keywire/state";
import { newId } from "@vandra/app";
import type { ComposerPart } from "agentui/native";
import { signal } from "nsh";
import type { NativeClient, Snapshot } from "./client/client.ts";
import type { Attached } from "./client/files.ts";
import { appendDraftParts } from "./draft-parts.ts";

// No write was attempted. The user must review the original conversation
// before deciding whether to dismiss the notice and reply manually.
export class UnverifiedReply extends Error {
  constructor() {
    super(
      "Could not verify the latest replies. Check the original conversation before dismissing.",
    );
  }
}

export type LocalSendStatus = "sending" | "failed" | "uncertain";

export type LocalSend = {
  readonly id: string;
  readonly cardReply?: boolean;
  readonly network: string;
  readonly node: string;
  readonly session: string;
  readonly parts: ComposerPart[];
  readonly text: string;
  readonly files: Attached[];
  readonly attachments: ReadonlyMap<string, Attached>;
  readonly steer: boolean;
  readonly talk: boolean;
  // Absent while another message owns this session's FIFO.
  startedAtMs?: number;
  // Kept as a notice only, never offered for another attempt.
  superseded?: boolean;
  unverified?: boolean;
  status: LocalSendStatus;
  error: string;
};

export type EnqueueSendOptions = {
  sentId?: string;
  cardReply?: boolean;
  retainOnFailure?: boolean;
  onDropped?: () => void;
  onLeave?: (snapshot: Snapshot) => void;
  network: string;
  node: string;
  session: string;
  parts: ComposerPart[];
  text: string;
  files: Attached[];
  attachments: ReadonlyMap<string, Attached>;
  steer: boolean;
  talk: boolean;
  send: (entry: LocalSend, owns: () => boolean) => Promise<void>;
  onSent?: (entry: LocalSend) => void;
  onFailed?: (entry: LocalSend, cause: unknown) => void;
  onUncertain?: (entry: LocalSend) => void;
};

type QueueRecord = {
  removing?: boolean;
  retainOnFailure?: boolean;
  onDropped?: () => void;
  onLeave?: (snapshot: Snapshot) => void;
  entry: LocalSend;
  send: EnqueueSendOptions["send"];
  onSent?: (entry: LocalSend) => void;
  onFailed?: (entry: LocalSend, cause: unknown) => void;
  onUncertain?: (entry: LocalSend) => void;
};

const scopeKey = (network: string, node: string, session: string) =>
  `${network}\0${node}\0${session}`;

/**
 * Merges two drafts and their attachment maps without dropping newly typed text
 * or colliding on attachment IDs (`file-1`, etc.).
 */
export function mergeDraftWithFiles(
  firstParts: ComposerPart[],
  firstFiles: ReadonlyMap<string, Attached>,
  secondParts: ComposerPart[],
  secondFiles: ReadonlyMap<string, Attached>,
): { parts: ComposerPart[]; files: Map<string, Attached> } {
  const mergedFiles = new Map<string, Attached>();
  let nextId = 0;
  for (const id of [...firstFiles.keys(), ...secondFiles.keys()]) {
    nextId = Math.max(nextId, Number(id.replace("file-", "")) || 0);
  }
  const remap = (parts: ComposerPart[], source: ReadonlyMap<string, Attached>): ComposerPart[] =>
    parts.map((part) => {
      if (!part.attachment) return part;
      const file = source.get(part.attachment.id);
      if (!file) return part;
      let id = part.attachment.id;
      if (mergedFiles.has(id)) {
        id = `file-${++nextId}`;
      }
      mergedFiles.set(id, file);
      return id === part.attachment.id ? part : { attachment: { ...part.attachment, id } };
    });

  const remappedFirst = remap(firstParts, firstFiles);
  const remappedSecond = remap(secondParts, secondFiles);
  return {
    parts: appendDraftParts(remappedFirst, remappedSecond),
    files: mergedFiles,
  };
}

/**
 * Client-scoped local-first send queue:
 * - Each `(network, node, session)` drains in strict FIFO order without blocking
 *   typing, other sessions, or other Nodes.
 * - Each entry carries a stable 26-char `id` (`sentId`) for deduplication with
 *   `Outbox` (`snapshot.unsent`) and the Node's committed transcript.
 * - Failures stay in place for explicit Retry or Put-back; `Uncertain` outcomes
 *   are never retried automatically.
 */
export class LocalSendQueue {
  constructor(private readonly client?: NativeClient) {}

  readonly #records = new Map<string, QueueRecord>();
  readonly #order: string[] = [];
  readonly #tails = new Map<string, Promise<void>>();
  readonly #version = signal(0);
  // The outbox stores blob names, not File objects. Keep a bounded handoff
  // window for previews and Edit, never as work that can be submitted again.
  readonly #recent = new Map<string, LocalSend>();

  recent(network: string, node: string, session: string) {
    this.#version();
    return [...this.#recent.values()].filter(
      (entry) => entry.network === network && entry.node === node && entry.session === session,
    );
  }

  forget(id: string) {
    if (this.#recent.delete(id)) this.#notify();
  }

  // Edits and voice capture can outlive the component that started them.
  // Ordinary navigation retains ownership, losing membership invalidates it.
  readonly #owners = new Map<string, { network: string; node: string }>();
  readonly #permits = new WeakMap<() => boolean, { network: string; node: string }>();
  ownership(network: string, node: string) {
    const key = scopeKey(network, node, "");
    const owner = this.#owners.get(key) ?? { network, node };
    this.#owners.set(key, owner);
    const owns = () => this.#owners.get(key) === owner;
    const current = this.client?.snapshot;
    if (current?.networkId === network && current.nodeId === node) this.#permits.set(owns, owner);
    return owns;
  }

  // Only a send started in the foreground may cross a Node switch. Consume
  // its permit once, and never carry it across removal and readmission.
  claimSend(network: string, node: string, owns: () => boolean) {
    const owner = this.#permits.get(owns);
    if (!owner || owner.network !== network || owner.node !== node || !owns()) return false;
    this.#permits.delete(owns);
    return true;
  }

  // Keep FIFO chains across a reconnect, but never across loss of access.
  prune(
    allowed: (network: string, node: string) => boolean,
    hold?: (network: string, node: string) => boolean,
  ) {
    const removed: Array<
      Pick<LocalSend, "id" | "text" | "network" | "node"> & {
        drop: () => void;
      }
    > = [];
    for (const [key, owner] of this.#owners) {
      if (!allowed(owner.network, owner.node)) this.#owners.delete(key);
    }
    for (const record of this.#records.values()) {
      const { entry, onDropped } = record;
      if (allowed(entry.network, entry.node) || (hold && record.removing)) continue;
      const { id, text, network, node } = entry;

      this.#tails.delete(scopeKey(entry.network, entry.node, entry.session));
      const drop = () => {
        if (this.#records.get(id) !== record) return;
        this.#remove(id);
        onDropped?.();
      };
      if (hold?.(network, node)) record.removing = true;
      else drop();
      removed.push({ id, text, network, node, drop });
    }
    for (const entry of this.#recent.values()) {
      if (!allowed(entry.network, entry.node)) this.forget(entry.id);
    }
    return removed;
  }

  #notify() {
    this.#version.set(this.#version() + 1);
  }

  forScope(network: string, node: string, session: string): LocalSend[] {
    this.#version();
    const out: LocalSend[] = [];
    for (const id of this.#order) {
      const rec = this.#records.get(id);
      if (
        !rec?.removing &&
        rec?.entry.network === network &&
        rec.entry.node === node &&
        rec.entry.session === session
      ) {
        out.push({ ...rec.entry });
      }
    }
    return out;
  }

  enqueue(options: EnqueueSendOptions): LocalSend {
    const entry: LocalSend = {
      id: options.sentId ?? newId(),
      cardReply: options.cardReply,
      network: options.network,
      node: options.node,
      session: options.session,
      parts: options.parts,
      text: options.text,
      files: options.files,
      attachments: new Map(options.attachments),
      steer: options.steer,
      talk: options.talk,
      status: "sending",
      error: "",
    };
    const record: QueueRecord = {
      entry,
      send: options.send,
      retainOnFailure: options.retainOnFailure,
      onDropped: options.onDropped,
      onLeave: options.onLeave,
      onSent: options.onSent,
      onFailed: options.onFailed,
      onUncertain: options.onUncertain,
    };
    this.#records.set(entry.id, record);
    this.#order.push(entry.id);
    this.#notify();
    this.#schedule(record);
    return { ...entry };
  }

  retry(id: string): boolean {
    const record = this.#records.get(id);
    if (record?.removing || record?.entry.status !== "failed" || record.entry.superseded)
      return false;
    record.entry.startedAtMs = undefined;
    record.entry.status = "sending";
    record.entry.error = "";
    this.#notify();
    this.#schedule(record);
    return true;
  }

  takeBack(
    id: string,
  ): { parts: ComposerPart[]; attachments: ReadonlyMap<string, Attached> } | undefined {
    const record = this.#records.get(id);
    if (!record || record.removing || record.entry.status === "sending") return undefined;
    this.#remove(id);
    return {
      parts: record.entry.parts,
      attachments: record.entry.attachments,
    };
  }

  // A background send must not consult a different session's mirrors.
  leaving(snapshot: Snapshot) {
    for (const { entry, onLeave } of this.#records.values()) {
      if (
        onLeave &&
        entry.status === "sending" &&
        entry.startedAtMs === undefined &&
        entry.network === snapshot.networkId &&
        entry.node === snapshot.nodeId &&
        entry.session === snapshot.selected
      )
        onLeave(snapshot);
    }
  }

  // Only retained entries still behind another upload may be withdrawn.
  // The scheduled task checks membership before starting its write.
  withdrawWaiting(id: string) {
    const record = this.#records.get(id);
    if (
      record?.removing ||
      !record?.retainOnFailure ||
      record.entry.status !== "sending" ||
      record.entry.startedAtMs !== undefined
    )
      return;
    this.#remove(id);
    record.onDropped?.();
  }

  dismiss(id: string): boolean {
    const record = this.#records.get(id);
    if (!record || record.removing || record.entry.status === "sending") return false;
    this.#remove(id);
    return true;
  }

  #remove(id: string) {
    if (!this.#records.delete(id)) return;
    const idx = this.#order.indexOf(id);
    if (idx >= 0) this.#order.splice(idx, 1);
    this.#notify();
  }

  #schedule(record: QueueRecord) {
    const { entry } = record;
    // Enqueue and explicit Retry both happen before waiting for a previous upload.
    const owns = this.ownership(entry.network, entry.node);
    const key = scopeKey(entry.network, entry.node, entry.session);
    const prev = this.#tails.get(key);
    const execute = async () => {
      if (record.removing || this.#records.get(entry.id) !== record || entry.status !== "sending")
        return;
      try {
        if (record.retainOnFailure) {
          entry.startedAtMs = Date.now();
          if (prev) this.#notify();
        }
        await record.send(entry, owns);
        if (record.removing || this.#records.get(entry.id) !== record) return;
        if (entry.files.length) {
          this.#recent.set(entry.id, entry);
          if (this.#recent.size > 8) this.#recent.delete(this.#recent.keys().next().value!);
        }
        this.#remove(entry.id);
        record.onSent?.(entry);
      } catch (cause) {
        if (record.removing || this.#records.get(entry.id) !== record) return;
        if (cause instanceof Uncertain || cause instanceof UnverifiedReply) {
          entry.unverified = cause instanceof UnverifiedReply;
          entry.status = "uncertain";
          entry.error =
            cause instanceof UnverifiedReply
              ? cause.message
              : "The Node cannot confirm this command's outcome. Inspect the conversation before dismissing it.";
          record.onUncertain?.(entry);
        } else if (record.onFailed && !record.retainOnFailure) {
          this.#remove(entry.id);
          record.onFailed(entry, cause);
          return;
        } else {
          entry.status = "failed";
          entry.error = String(cause);
          record.onFailed?.(entry, cause);
        }
        this.#notify();
      }
    };
    const run = prev ? prev.catch(() => {}).then(execute) : execute();
    const tail = run.finally(() => {
      if (this.#tails.get(key) === tail) this.#tails.delete(key);
    });
    this.#tails.set(key, tail);
  }
}

const queues = new WeakMap<NativeClient, LocalSendQueue>();

export function localSendsFor(client: NativeClient): LocalSendQueue {
  let queue = queues.get(client);
  if (!queue) {
    queue = new LocalSendQueue(client);
    queues.set(client, queue);
  }
  return queue;
}
