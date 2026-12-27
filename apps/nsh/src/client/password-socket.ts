import { PairSocket } from "vandra-mobile";

const MAX_FRAME = 1 << 20;
const MAX_QUEUED = 8;

// keywire opens its socket synchronously before pair() first yields. Restore the
// constructor immediately, so roster reconnects, relay and LAN retain nsh's socket.
export function withPasswordSocket<T>(url: string, start: () => T): T {
  const globals = globalThis as unknown as { WebSocket: typeof WebSocket };
  const standard = globals.WebSocket;
  globals.WebSocket = new Proxy(standard, {
    construct(target, args) {
      if (String(args[0]) === url && args[1] === "keywire.v1") return new PasswordSocket(url);
      return Reflect.construct(target, args);
    },
  });
  try {
    return start();
  } finally {
    globals.WebSocket = standard;
  }
}

class PasswordSocket extends EventTarget {
  readonly url: string;
  readonly protocol = "keywire.v1";
  binaryType = "arraybuffer";
  readyState = 0;
  bufferedAmount = 0;
  onopen: ((event: Event) => void) | null = null;
  onmessage: ((event: Event & { data: ArrayBuffer }) => void) | null = null;
  onerror: ((event: Event) => void) | null = null;
  onclose: ((event: Event & { code: number }) => void) | null = null;
  #id?: number;
  #queued = 0;
  #sending = Promise.resolve();
  constructor(url: string) {
    super();
    this.url = url;
    void this.#open();
  }
  async #open() {
    try {
      const origin = new URL(this.url).origin.replace(/^ws:/, "http:");
      const id = await PairSocket.open(this.url, origin);
      if (this.readyState !== 0) {
        await PairSocket.close(id);
        return;
      }
      this.#id = id;
      this.readyState = 1;
      const opened = new Event("open");
      this.onopen?.(opened);
      this.dispatchEvent(opened);
      while (this.readyState === 1) {
        const data = await PairSocket.receive(id);
        if (this.readyState !== 1) break;
        if (data === null) {
          this.close();
          break;
        }
        if (data === "") continue;
        // Native frames carry a prefix so an empty frame differs from a polling timeout.
        const raw = atob(data.slice(1));
        const bytes = Uint8Array.from(raw, (character) => character.charCodeAt(0));
        const event = Object.assign(new Event("message"), { data: bytes.buffer });
        this.onmessage?.(event);
        this.dispatchEvent(event);
      }
    } catch {
      this.#fail();
    }
  }
  send(value: ArrayBuffer | ArrayBufferView) {
    if (this.readyState !== 1) throw new Error("Pairing socket is not open.");
    const bytes =
      value instanceof ArrayBuffer
        ? new Uint8Array(value)
        : new Uint8Array(value.buffer, value.byteOffset, value.byteLength);
    if (bytes.length > MAX_FRAME || this.#queued >= MAX_QUEUED) {
      this.#fail();
      throw new Error("Pairing send limit exceeded.");
    }
    let raw = "";
    for (const byte of bytes) raw += String.fromCharCode(byte);
    const data = btoa(raw);
    const length = bytes.length;
    const id = this.#id!;
    this.#queued++;
    this.bufferedAmount += length;
    this.#sending = this.#sending
      .then(async () => {
        if (this.readyState === 1) await PairSocket.send(id, data);
      })
      .catch(() => this.#fail())
      .finally(() => {
        this.#queued--;
        this.bufferedAmount -= length;
      });
  }
  #fail() {
    if (this.readyState === 3) return;
    const error = new Event("error");
    this.onerror?.(error);
    this.dispatchEvent(error);
    this.close();
  }
  close() {
    if (this.readyState === 3) return;
    this.readyState = 3;
    if (this.#id !== undefined) void PairSocket.close(this.#id);
    const event = Object.assign(new Event("close"), { code: 1000 });
    this.onclose?.(event);
    this.dispatchEvent(event);
  }
}
