// keywire coalesces writes after every microtask in the current turn. A
// microtask here would flush too soon; native timers provide the next task.
const MAX_PENDING = 128;
const MAX_TEXT = 65536;
type MessageData = null | undefined | boolean | number | string;
type Handler = ((event: PortMessageEvent) => void) | null;

export class PortMessageEvent extends Event {
  constructor(readonly data: MessageData) {
    super("message");
  }
}

// Only scalar messages are needed by keywire's scheduler. Objects and
// transfers fail explicitly instead of pretending to implement structured clone.
export class TaskMessagePort extends EventTarget {
  #peer?: TaskMessagePort;
  #queue: MessageData[] = [];
  #started = false;
  #closed = false;
  #timer?: number;
  #handler: Handler = null;

  entangle(peer: TaskMessagePort) {
    this.#peer = peer;
  }

  get onmessage(): Handler {
    return this.#handler;
  }
  set onmessage(handler: Handler) {
    this.#handler = handler;
    if (handler) this.start();
  }

  postMessage(data: unknown, transfer: unknown[] = []) {
    if (
      transfer.length ||
      (data !== null && !["undefined", "boolean", "number", "string"].includes(typeof data))
    ) {
      throw new DOMException("Only scalar messages are supported", "DataCloneError");
    }
    if (typeof data === "string" && data.length > MAX_TEXT)
      throw new RangeError("Message is too large");
    const peer = this.#peer;
    if (this.#closed || !peer || peer.#closed) return;
    if (peer.#queue.length >= MAX_PENDING) throw new RangeError("Message queue is full");
    peer.#queue.push(data as MessageData);
    peer.#schedule();
  }

  start() {
    if (this.#closed) return;
    this.#started = true;
    this.#schedule();
  }

  close() {
    this.#closed = true;
    this.#queue = [];
    clearTimeout(this.#timer);
    this.#timer = undefined;
    this.#peer = undefined;
    this.#handler = null;
  }

  #schedule() {
    if (!this.#started || this.#closed || !this.#queue.length || this.#timer !== undefined) return;
    this.#timer = setTimeout(() => {
      this.#timer = undefined;
      const event = new PortMessageEvent(this.#queue.shift());
      try {
        this.dispatchEvent(event);
        this.#handler?.call(this, event);
      } finally {
        this.#schedule();
      }
    }, 0);
  }
}

export class TaskMessageChannel {
  readonly port1 = new TaskMessagePort();
  readonly port2 = new TaskMessagePort();
  constructor() {
    this.port1.entangle(this.port2);
    this.port2.entangle(this.port1);
  }
}

const runtime = globalThis as typeof globalThis & {
  MessageChannel?: typeof TaskMessageChannel;
  MessagePort?: typeof TaskMessagePort;
};
runtime.MessageChannel ??= TaskMessageChannel;
runtime.MessagePort ??= TaskMessagePort;
