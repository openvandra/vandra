import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  newCommandId,
  type PendingCommand,
  type Remote,
  Uncertain,
} from "@openvandra/keywire/state";
import {
  type Attachment,
  newId,
  SendMessageSchema,
  type SentFile,
  type SentMessage,
} from "@vandra/app";

export const hex = (value: Uint8Array) =>
  Array.from(value, (b) => b.toString(16).padStart(2, "0")).join("");
const unhex = (value: string) =>
  Uint8Array.from(value.match(/../g) ?? [], (b) => Number.parseInt(b, 16));
const MAX_BYTES = 256 * 1024;
const DAY = 24 * 60 * 60 * 1000;
type Status = "pending" | "accepted" | "rejected" | "uncertain" | "stale";
type Held = PendingCommand & { atMs: number; status: Status; error: string };
export type Unsent = {
  id: string;
  sentId?: string;
  attachments?: readonly Attachment[];
  session: string;
  text: string;
  status: Status;
  error: string;
};
export interface OutboxStorage {
  read(): Promise<string | null>;
  write(value: string): Promise<void>;
}
type Transport = Pick<Remote, "resume" | "watchPending" | "withdraw">;

export class Outbox {
  #held = new Map<string, Held>();
  #running = new Set<string>();
  #closed = false;
  #tail: Promise<void> = Promise.resolve();
  #writes = 0;
  #version = 0;
  #persistedVersion = 0;
  #unwatch: () => void;
  constructor(
    private remote: Transport,
    private storage: OutboxStorage,
    readonly sender: string,
    private changed: () => void,
    private now = Date.now,
  ) {
    this.#unwatch = remote.watchPending(async (pending) => {
      let changed = false;
      for (const p of pending) {
        const held = this.#held.get(hex(p.id));
        if (held) {
          Object.assign(held, p);
          changed = true;
        }
      }
      if (!changed) return;
      try {
        await this.#persist();
      } catch {
        // keywire waits for the watcher but ignores its rejection. Withdraw
        // before it returns, so an unstored epoch never reaches the Node.
        for (const p of pending) this.remote.withdraw(p.id);
        throw new Error("Could not retain command recovery state");
      }
    });
  }
  static #decode(raw: string | null, now: () => number) {
    const messages = new Map<string, Held>();
    if (raw) {
      if (raw.length > MAX_BYTES * 2 + 8192) throw new Error("Saved outbox exceeds limit");
      const rows: unknown = JSON.parse(raw);
      if (!Array.isArray(rows) || rows.length > 8) throw new Error("Invalid saved outbox");
      let size = 0;
      for (const row of rows) {
        if (
          row?.name !== "session.send" ||
          !/^[0-9a-f]{32}$/.test(row.id) ||
          typeof row.payload !== "string" ||
          !/^(?:[0-9a-f]{2})*$/.test(row.payload) ||
          row.payload.length > 132 * 1024 ||
          (row.epoch !== undefined && !/^[0-9a-f]{32}$/.test(row.epoch)) ||
          !Number.isSafeInteger(row.sinceMs) ||
          row.sinceMs < 0 ||
          !Number.isSafeInteger(row.atMs) ||
          row.atMs < 0 ||
          !["pending", "accepted", "rejected", "uncertain", "stale"].includes(row.status) ||
          typeof row.error !== "string" ||
          row.error.length > 2048
        )
          throw new Error("Invalid saved outbox");
        const payload = unhex(row.payload);
        size += payload.length;
        if (size > MAX_BYTES) throw new Error("Saved outbox exceeds limit");
        const message = fromBinary(SendMessageSchema, payload);
        if (!message.sessionId || !message.sentId) throw new Error("Invalid saved message");
        const held: Held = {
          ...row,
          id: unhex(row.id),
          payload,
          epoch: row.epoch === undefined ? undefined : unhex(row.epoch),
        };
        if (held.status === "pending" && now() - held.atMs >= DAY) held.status = "stale";
        if (messages.has(row.id)) throw new Error("Duplicate saved command");
        messages.set(row.id, held);
      }
    }
    return messages;
  }
  // Read an inactive Node's last writes without starting a transport or resuming them.
  static saved(raw: string | null) {
    return Outbox.#list(Outbox.#decode(raw, Date.now));
  }
  async start(recovered?: () => Promise<ReadonlySet<string>>) {
    this.#held = Outbox.#decode(await this.storage.read(), this.now);
    // The draft may be the only durable record of removal. Drop just those
    // messages before resuming, even if the user later clears the draft.
    if (this.#held.size && recovered) {
      const ids = await recovered();
      const count = this.#held.size;
      if (ids.size)
        for (const row of this.list())
          if (row.sentId && ids.has(row.sentId)) this.#held.delete(row.id);
      if (this.#held.size !== count) await this.#persist();
    }
    this.changed();
    for (const held of this.#held.values()) if (held.status === "pending") this.#submit(held);
  }
  list(): Unsent[] {
    return Outbox.#list(this.#held);
  }
  static #list(messages: Map<string, Held>): Unsent[] {
    return [...messages].map(([id, h]) => {
      const message = fromBinary(SendMessageSchema, h.payload);
      return {
        id,
        sentId: message.sentId,
        session: message.sessionId,
        text: message.text,
        attachments: message.attachments,
        status: h.status,
        error: h.error,
      };
    });
  }
  async send(
    sessionId: string,
    text: string,
    attachments: SentFile[] = [],
    steer = false,
    sentId = newId(),
  ) {
    if (this.#closed) throw new Error("Outbox is closed");
    const payload = toBinary(
      SendMessageSchema,
      create(SendMessageSchema, { sessionId, text, attachments, steer, sentId }),
    );
    if (
      this.#held.size >= 8 ||
      [...this.#held.values()].reduce((n, h) => n + h.payload.length, payload.length) > MAX_BYTES
    )
      throw new Error("Resolve pending messages before sending more");
    const held: Held = {
      id: newCommandId(),
      name: "session.send",
      payload,
      sinceMs: this.now(),
      atMs: this.now(),
      status: "pending",
      error: "",
    };
    const id = hex(held.id);
    this.#held.set(id, held);
    try {
      await this.#persist();
    } catch (error) {
      this.#held.delete(id);
      throw error;
    }
    if (!this.#closed) this.changed();
    this.#submit(held);
  }
  #submit(held: Held) {
    const id = hex(held.id);
    if (this.#running.has(id) || this.#closed) return;
    this.#running.add(id);
    void this.remote
      .resume(held)
      .then(async (outcome) => {
        if (this.#closed || !this.#held.has(id)) return;
        held.status = outcome.accepted ? "accepted" : "rejected";
        held.error = outcome.accepted ? "" : outcome.message.slice(0, 2048);
        await this.#persist();
      })
      .catch(async (error) => {
        if (this.#closed || !this.#held.has(id)) return;
        held.status = "uncertain";
        held.error =
          error instanceof Uncertain
            ? "The Node cannot confirm this command's outcome. Inspect the conversation before dismissing it."
            : "Delivery could not be confirmed. Check again after reconnecting.";
        await this.#persist().catch(() => {});
      })
      .finally(() => {
        this.#running.delete(id);
        if (!this.#closed) this.changed();
      });
  }
  async check(id: string) {
    const held = this.#held.get(id);
    if (!held || this.#running.has(id) || held.status === "accepted" || held.status === "rejected")
      return;
    held.status = "pending";
    held.error = "";
    await this.#persist();
    if (!this.#closed) this.changed();
    this.#submit(held);
  }
  async dismiss(id: string) {
    const held = this.#held.get(id);
    if (!held) return;
    this.#held.delete(id);
    this.remote.withdraw(held.id);
    await this.#persist();
    if (!this.#closed) this.changed();
  }
  async settle(session: string, sent: readonly SentMessage[]) {
    if (this.#closed) return;
    const ids = new Set(sent.filter((m) => m.sender === this.sender).map((m) => m.sentId));
    let changed = false;
    for (const [id, held] of this.#held) {
      const message = fromBinary(SendMessageSchema, held.payload);
      if (message.sessionId === session && ids.has(message.sentId)) {
        this.#held.delete(id);
        this.remote.withdraw(held.id);
        changed = true;
      }
    }
    if (changed) {
      try {
        await this.#persist();
      } catch (error) {
        if (this.#closed) return;
        throw error;
      }
      if (!this.#closed) this.changed();
    }
  }
  #persist(allowClosed = false): Promise<void> {
    if (this.#closed && !allowClosed) return Promise.reject(new Error("Outbox is closed"));
    if (this.#writes >= 16) return Promise.reject(new Error("Too many outbox writes"));
    const target = ++this.#version;
    this.#writes++;
    const write = this.#tail
      .catch(() => {})
      .then(async () => {
        if (!allowClosed && this.#persistedVersion >= target) return;
        if (this.#closed && !allowClosed) throw new Error("Outbox is closed");
        const snapVersion = this.#version;
        await this.storage.write(
          JSON.stringify(
            [...this.#held.values()].map((h) => ({
              ...h,
              id: hex(h.id),
              payload: hex(h.payload),
              epoch: h.epoch && hex(h.epoch),
            })),
          ),
        );
        if (snapVersion > this.#persistedVersion) this.#persistedVersion = snapVersion;
      });
    this.#tail = write.finally(() => {
      this.#writes--;
    });
    return this.#tail;
  }
  close() {
    this.#closed = true;
    this.#unwatch();
  }
  async drain(): Promise<void> {
    await this.#tail.catch(() => {});
  }
  async clear() {
    this.close();
    for (const h of this.#held.values()) this.remote.withdraw(h.id);
    this.#held.clear();
    await this.#persist(true);
  }
}
