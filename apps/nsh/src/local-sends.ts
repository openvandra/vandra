import { Uncertain } from "@openvandra/keywire/state";
import { newId } from "@vandra/app";
import type { ComposerPart } from "agentui/native";
import { signal } from "nsh";
import type { NativeClient } from "./client/client.ts";
import type { Attached } from "./client/files.ts";
import { appendDraftParts } from "./draft-parts.ts";

export type LocalSendStatus = "sending" | "failed" | "uncertain";

export type LocalSend = {
  readonly id: string;
  readonly network: string;
  readonly node: string;
  readonly session: string;
  readonly parts: ComposerPart[];
  readonly text: string;
  readonly files: Attached[];
  readonly attachments: ReadonlyMap<string, Attached>;
  readonly steer: boolean;
  readonly talk: boolean;
  status: LocalSendStatus;
  error: string;
};

export type EnqueueSendOptions = {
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
  prune(allowed: (network: string, node: string) => boolean) {
    const removed: Pick<LocalSend, "id" | "text" | "network" | "node">[] = [];
    for (const [key, owner] of this.#owners) {
      if (!allowed(owner.network, owner.node)) this.#owners.delete(key);
    }
    for (const { entry } of this.#records.values()) {
      if (allowed(entry.network, entry.node)) continue;
      const { id, text, network, node } = entry;
      removed.push({ id, text, network, node });
      this.#tails.delete(scopeKey(entry.network, entry.node, entry.session));
      this.#remove(entry.id);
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
      id: newId(),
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
    if (record?.entry.status !== "failed") return false;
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
    if (!record || record.entry.status === "sending") return undefined;
    this.#remove(id);
    return {
      parts: record.entry.parts,
      attachments: record.entry.attachments,
    };
  }

  dismiss(id: string): boolean {
    const record = this.#records.get(id);
    if (!record || record.entry.status === "sending") return false;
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
      if (!this.#records.has(entry.id) || entry.status !== "sending") return;
      try {
        await record.send(entry, owns);
        if (!this.#records.has(entry.id)) return;
        if (entry.files.length) {
          this.#recent.set(entry.id, entry);
          if (this.#recent.size > 8) this.#recent.delete(this.#recent.keys().next().value!);
        }
        this.#remove(entry.id);
        record.onSent?.(entry);
      } catch (cause) {
        if (!this.#records.has(entry.id)) return;
        if (cause instanceof Uncertain) {
          entry.status = "uncertain";
          entry.error =
            "The Node cannot confirm this command's outcome. Inspect the conversation before dismissing it.";
          record.onUncertain?.(entry);
        } else if (record.onFailed) {
          this.#remove(entry.id);
          record.onFailed(entry, cause);
          return;
        } else {
          entry.status = "failed";
          entry.error = String(cause);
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
