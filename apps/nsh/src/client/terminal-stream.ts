import type { openWorkspaceTerminal } from "@vandra/app";

export type TerminalChannel = Awaited<ReturnType<typeof openWorkspaceTerminal>>;
export type TerminalScreen = Awaited<ReturnType<TerminalChannel["next"]>>;
export type TerminalState = {
  phase: "connecting" | "running" | "closed" | "error";
  shell: string;
  error?: string;
};
type Sink = { write(data: string): void; reset(): void; focus(): void };
const CHUNK = 16384;
const MAX_INPUT = 32;

/** One receive at a time: rendering has no completion callback, so yield between bounded writes. */
export class TerminalStream {
  #channel?: TerminalChannel;
  #live = true;
  #running = false;
  #queue: Parameters<TerminalChannel["send"]>[0][] = [];
  #sending = false;
  #size?: { cols: number; rows: number };
  #timer?: ReturnType<typeof setTimeout>;
  #resume?: () => void;
  constructor(
    private sink: Sink,
    private changed: (state: TerminalState) => void,
    private screen: (screen: TerminalScreen) => void = () => {},
  ) {}
  async connect(open: () => Promise<TerminalChannel>) {
    this.changed({ phase: "connecting", shell: "" });
    try {
      const channel = await open();
      if (!this.#live) return channel.end();
      this.#channel = channel;
      let decoder = new TextDecoder();
      let first = true;
      while (this.#live) {
        const screen = await channel.next();
        if (!this.#live) return;
        if (screen.data.length > 65536)
          throw new Error("Terminal output exceeds the screen limit.");
        if (screen.restart) {
          decoder = new TextDecoder();
          this.sink.reset();
        }
        this.#running = screen.running;
        if (!screen.running) this.#queue = [];
        this.screen(screen);
        for (let at = 0; at < screen.data.length; at += CHUNK) {
          this.sink.write(decoder.decode(screen.data.subarray(at, at + CHUNK), { stream: true }));
          await new Promise<void>((resolve) => {
            this.#resume = resolve;
            this.#timer = setTimeout(resolve, 16);
          });
          this.#resume = undefined;
          this.#timer = undefined;
          if (!this.#live) return;
        }
        if (!screen.running) this.sink.write(decoder.decode());
        this.changed({ phase: screen.running ? "running" : "closed", shell: screen.shell });
        if (first && screen.running) {
          first = false;
          if (this.#size) this.#send({ case: "size", value: this.#size });
          this.sink.focus();
        }
      }
    } catch (cause) {
      this.#fail(cause);
    }
  }
  input(data: string) {
    if (!this.#live || !this.#running) return;
    // Bound before encoding; UTF-8 needs at most three bytes per UTF-16 code unit.
    if (data.length > CHUNK * MAX_INPUT)
      return this.#fail(new Error("Terminal input limit reached."));
    const bytes = new TextEncoder().encode(data);
    if (Math.ceil(bytes.length / CHUNK) + this.#queue.length + Number(this.#sending) > MAX_INPUT)
      return this.#fail(new Error("Terminal input limit reached."));
    for (let at = 0; at < bytes.length; at += CHUNK)
      this.#send({ case: "data", value: bytes.slice(at, at + CHUNK) });
  }
  resize(cols: number, rows: number) {
    if (!Number.isInteger(cols) || !Number.isInteger(rows) || cols < 1 || rows < 1) return;
    this.#size = { cols: Math.min(cols, 1000), rows: Math.min(rows, 1000) };
    if (this.#running) {
      this.#queue = this.#queue.filter((action) => action.case !== "size");
      this.#send({ case: "size", value: this.#size });
    }
  }
  stop() {
    this.#send({ case: "stop", value: true });
  }
  #send(action: Parameters<TerminalChannel["send"]>[0]) {
    if (!this.#live || !this.#running || !this.#channel) return;
    if (this.#queue.length + Number(this.#sending) >= MAX_INPUT)
      return this.#fail(new Error("Terminal input limit reached."));
    this.#queue.push(action);
    void this.#drain();
  }
  async #drain() {
    if (this.#sending) return;
    this.#sending = true;
    try {
      while (this.#live && this.#queue.length) await this.#channel!.send(this.#queue.shift()!);
    } catch (cause) {
      this.#fail(cause);
    } finally {
      this.#sending = false;
    }
  }
  #fail(cause: unknown) {
    if (!this.#live) return;
    this.close();
    this.changed({ phase: "error", shell: "", error: String(cause) });
  }
  close() {
    this.#live = false;
    this.#running = false;
    this.#queue = [];
    this.#channel?.end();
    if (this.#timer !== undefined) clearTimeout(this.#timer);
    this.#resume?.();
    this.#resume = undefined;
  }
}
