import type { openWorkspaceTerminal } from "@vandra/app";
import {
  isFocusReport,
  isTerminalAutoReply,
  TERMINAL_MAX_DIMENSION,
  TERMINAL_MAX_INPUT_BYTES,
  TERMINAL_MAX_OUTPUT_BYTES,
  TERMINAL_MAX_PENDING_INPUTS,
  TERMINAL_MAX_PUT_BYTES,
  TERMINAL_MAX_PUT_FILES,
  type TerminalDisplayFacts,
  terminalPutName,
} from "../shared/terminalProtocol.ts";

export type TerminalChannel = Awaited<ReturnType<typeof openWorkspaceTerminal>>;
export type TerminalScreen = Awaited<ReturnType<TerminalChannel["next"]>>;
export type TerminalSize = { cols: number; rows: number };
export type TerminalState = {
  phase: "connecting" | "running" | "closed" | "error";
  shell: string;
  error?: string;
  leader?: boolean;
  lockedSize?: TerminalSize | null;
  reason?: string;
  exitCode?: number;
  signal?: number;
};
export type TerminalStreamOptions = {
  native?: boolean;
  canObserve?: boolean;
  observe?: boolean;
  initialSize?: boolean;
  resumed?: boolean;
  touchFirst?: boolean;
  openedSize?: TerminalSize;
  /**
   * Called before writing screen bytes when an authoritative PTY grid arrives
   * from a live plugin terminal. May await layout settle so bytes render onto
   * the authoritative grid without echoing a resize back to the server.
   */
  onServerSize?: (size: TerminalSize, leader: boolean) => Promise<void> | void;
};
type Sink = { write(data: string): void; reset(): void; focus(): void };
type Action = Parameters<TerminalChannel["send"]>[0];
type PutTask =
  | { kind: "paste"; run: () => Promise<void> }
  | { kind: "input"; chunks: Uint8Array[]; totalBytes: number };

const CHUNK = TERMINAL_MAX_INPUT_BYTES;
const MAX_INPUT = TERMINAL_MAX_PENDING_INPUTS;
const MAX_OUTPUT = TERMINAL_MAX_OUTPUT_BYTES;
const MAX_DIMENSION = TERMINAL_MAX_DIMENSION;

/**
 * Bidirectional terminal stream controller for both workspace shells and
 * live plugin terminals (`terminal_stream` / herdr-core / rex).
 *
 * One receive at a time: rendering has no completion callback, so yield
 * between bounded writes.
 */
export class TerminalStream {
  #channel?: TerminalChannel;
  #live = true;
  #running = false;
  #queue: Action[] = [];
  #sending = false;
  #inputQueue: PutTask[] = [];
  #drainingInput = false;
  #size?: TerminalSize;
  #lockedSize: TerminalSize | null = null;
  #leader = false;
  #typing = false;
  #writing = 0;
  #applyingServerSize = false;
  #timer?: ReturnType<typeof setTimeout>;
  #resume?: () => void;
  readonly #native: boolean;
  readonly #canObserve: boolean;
  readonly #observe: boolean;
  readonly #initialSize: boolean;
  readonly #resumed: boolean;
  readonly #touchFirst: boolean;
  readonly #openedSize?: TerminalSize;
  readonly #onServerSize?: (size: TerminalSize, leader: boolean) => Promise<void> | void;

  constructor(
    private sink: Sink,
    private changed: (state: TerminalState) => void,
    private screen: (screen: TerminalScreen) => void = () => {},
    options: TerminalStreamOptions = {},
  ) {
    this.#native = Boolean(options.native);
    this.#canObserve = Boolean(options.canObserve);
    this.#observe = Boolean(options.observe);
    this.#initialSize = Boolean(options.initialSize);
    this.#resumed = Boolean(options.resumed);
    this.#touchFirst = Boolean(options.touchFirst);
    this.#openedSize = options.openedSize;
    this.#onServerSize = options.onServerSize;
  }

  get lockedSize(): TerminalSize | null {
    return this.#lockedSize;
  }

  get leader(): boolean {
    return this.#leader;
  }

  async connect(open: () => Promise<TerminalChannel>) {
    this.#emit({ phase: "connecting", shell: "" });
    try {
      const channel = await open();
      if (!this.#live) return channel.end();
      this.#channel = channel;
      let decoder = new TextDecoder();
      let first = true;
      while (this.#live) {
        const screen = await channel.next();
        if (!this.#live) return;
        if (screen.data.length > MAX_OUTPUT)
          throw new Error("Terminal output exceeds the screen limit.");
        this.screen(screen);
        // Apply authoritative PTY grid in-band before writing subsequent bytes.
        let promotedAtDifferentSize = false;
        if (this.#canObserve && screen.cols > 0 && screen.rows > 0) {
          const cols = Math.min(MAX_DIMENSION, screen.cols);
          const rows = Math.min(MAX_DIMENSION, screen.rows);
          const wasLocked = this.#lockedSize !== null;
          this.#leader = screen.leader;
          this.#lockedSize = this.#observe || !screen.leader ? { cols, rows } : null;
          promotedAtDifferentSize =
            wasLocked &&
            screen.leader &&
            !this.#observe &&
            this.#size !== undefined &&
            (this.#size.cols !== cols || this.#size.rows !== rows);
          if (this.#onServerSize) {
            this.#applyingServerSize = true;
            try {
              await this.#onServerSize({ cols, rows }, screen.leader);
            } finally {
              this.#applyingServerSize = false;
            }
            if (!this.#live) return;
          }
        }
        if (screen.restart) {
          decoder = new TextDecoder();
          this.#write(() => this.sink.reset());
        }
        this.#running = screen.running;
        if (!screen.running) {
          this.#queue = [];
          this.#inputQueue = [];
          this.#typing = false;
        }
        for (let at = 0; at < screen.data.length; at += CHUNK) {
          const chunk = decoder.decode(screen.data.subarray(at, at + CHUNK), { stream: true });
          this.#write(() => this.sink.write(chunk));
          await new Promise<void>((resolve) => {
            this.#resume = resolve;
            this.#timer = setTimeout(resolve, 16);
          });
          this.#resume = undefined;
          this.#timer = undefined;
          if (!this.#live) return;
        }
        if (!screen.running) {
          const tail = decoder.decode();
          if (tail) this.#write(() => this.sink.write(tail));
        }
        this.#emit({
          phase: screen.running ? "running" : "closed",
          shell: screen.shell,
          reason: screen.running ? undefined : screen.reason,
          exitCode: screen.running ? undefined : screen.exitCode,
          signal: screen.running ? undefined : screen.signal,
        });
        if (this.#native && !screen.running) {
          this.close();
          return;
        }
        if (promotedAtDifferentSize && screen.running && this.#size) {
          this.#queue = this.#queue.filter((action) => action.case !== "size");
          this.#send({
            case: "size",
            value: this.#typing ? { ...this.#size, typing: true } : this.#size,
          });
        }
        if (first && screen.running) {
          first = false;
          const passiveFollower =
            this.#canObserve && (this.#resumed || (screen.cols > 0 && !screen.leader));
          if (!this.#observe && !passiveFollower) {
            if (
              this.#size &&
              (!this.#initialSize ||
                !this.#openedSize ||
                this.#size.cols !== this.#openedSize.cols ||
                this.#size.rows !== this.#openedSize.rows)
            ) {
              this.#send({ case: "size", value: this.#size });
            }
            if (!this.#touchFirst) this.sink.focus();
          }
        }
      }
    } catch (cause) {
      this.#fail(cause);
    }
  }

  input(data: string, explicitAutomatic?: boolean) {
    if (!this.#live || !this.#running || this.#observe) return;
    const automatic =
      this.#canObserve && (explicitAutomatic ?? (this.#writing > 0 || isTerminalAutoReply(data)));
    if (automatic && isFocusReport(data)) return;
    // Bound before encoding; UTF-8 needs at most three bytes per UTF-16 code unit.
    if (data.length > CHUNK * MAX_INPUT)
      return this.#fail(new Error("Terminal input limit reached."));
    const bytes = new TextEncoder().encode(data);
    if (!bytes.length) return;
    // On touch/phone viewports, claim PTY size while actively typing.
    if (!automatic && this.#canObserve && this.#touchFirst && !this.#typing && this.#size) {
      this.#typing = true;
      this.#send({ case: "size", value: { ...this.#size, typing: true } });
    }
    // Keep human keystrokes ordered behind any in-flight file paste upload so
    // Enter never submits before the pasted path arrives.
    if (!automatic && (this.#drainingInput || this.#inputQueue.length > 0)) {
      const maxQueuedBytes = CHUNK * MAX_INPUT;
      const tail = this.#inputQueue[this.#inputQueue.length - 1];
      if (tail?.kind === "input") {
        if (tail.totalBytes + bytes.length > maxQueuedBytes)
          return this.#fail(new Error("Terminal input limit reached."));
        tail.chunks.push(bytes);
        tail.totalBytes += bytes.length;
      } else {
        if (bytes.length > maxQueuedBytes)
          return this.#fail(new Error("Terminal input limit reached."));
        this.#inputQueue.push({ kind: "input", chunks: [bytes], totalBytes: bytes.length });
      }
      this.#drainInputQueue();
      return;
    }
    if (Math.ceil(bytes.length / CHUNK) + this.#queue.length + Number(this.#sending) > MAX_INPUT)
      return this.#fail(new Error("Terminal input limit reached."));
    const actionCase = automatic ? "automatic" : "data";
    for (let at = 0; at < bytes.length; at += CHUNK)
      this.#send({ case: actionCase, value: bytes.slice(at, at + CHUNK) });
  }

  resize(cols: number, rows: number, opts: { userInitiated?: boolean } = {}) {
    if (!Number.isInteger(cols) || !Number.isInteger(rows) || cols < 1 || rows < 1) return;
    const next = { cols: Math.min(cols, MAX_DIMENSION), rows: Math.min(rows, MAX_DIMENSION) };
    if (this.#applyingServerSize) return;
    if (this.#observe) {
      this.#size = next;
      return;
    }
    // Avoid echoing resize back while mirroring another leader's authoritative
    // grid unless the user explicitly resized the viewport to reclaim control.
    if (this.#lockedSize && !opts.userInitiated) {
      return;
    }
    this.#size = next;
    if (this.#lockedSize && opts.userInitiated) {
      this.#lockedSize = null;
    }
    if (this.#running) {
      this.#queue = this.#queue.filter((action) => action.case !== "size");
      this.#send({
        case: "size",
        value: this.#typing ? { ...next, typing: true } : next,
      });
    }
  }

  focus(focused: boolean) {
    if (!this.#live || !this.#running || !this.#canObserve || this.#observe) return;
    if (focused) {
      if (this.#touchFirst && this.#size) {
        this.#typing = true;
        this.#send({ case: "size", value: { ...this.#size, typing: true } });
      }
      this.#send({ case: "focus", value: true });
      return;
    }
    if (this.#typing) {
      this.#typing = false;
      this.#send({ case: "release", value: true });
    }
    this.#send({ case: "focus", value: false });
  }

  release() {
    if (!this.#live || !this.#running || !this.#canObserve || this.#observe) return;
    this.#typing = false;
    this.#send({ case: "release", value: true });
  }

  facts(display: TerminalDisplayFacts) {
    if (!this.#live || !this.#running || !this.#canObserve || this.#observe) return;
    // While mirroring another leader's grid, update display facts without
    // overwriting this viewer's preferred grid on the server.
    const sendGrid = this.#lockedSize === null && this.#size !== undefined;
    this.#queue = this.#queue.filter((action) => action.case !== "facts");
    this.#send({
      case: "facts",
      value: {
        display,
        cols: sendGrid ? this.#size!.cols : 0,
        rows: sendGrid ? this.#size!.rows : 0,
      },
    });
  }

  putFiles(
    files: readonly { file: Blob; name?: string; type?: string }[],
    onNotice?: (
      message:
        | { key: "tooMany" }
        | { key: "tooLarge"; name: string }
        | { key: "error"; message: string },
    ) => void,
  ) {
    if (!this.#live || !this.#running || this.#observe || !this.#channel) return;
    if (files.length === 0) return;
    if (files.length > TERMINAL_MAX_PUT_FILES) {
      onNotice?.({ key: "tooMany" });
      return;
    }
    if (this.#inputQueue.length >= MAX_INPUT) {
      onNotice?.({ key: "tooMany" });
      return;
    }
    const channel = this.#channel;
    this.#inputQueue.push({
      kind: "paste",
      run: async () => {
        for (const item of files) {
          if (!this.#live || !this.#running || this.#channel !== channel) return;
          const name = terminalPutName({
            name: item.name ?? (item.file instanceof File ? item.file.name : undefined),
            type: item.type ?? item.file.type,
          });
          if (item.file.size > TERMINAL_MAX_PUT_BYTES) {
            onNotice?.({ key: "tooLarge", name });
            continue;
          }
          try {
            const blob = await channel.upload(item.file);
            if (!this.#live || !this.#running || this.#channel !== channel) return;
            await this.#sendAwait({ case: "put", value: { blob, name } });
          } catch (cause) {
            if (!this.#live || this.#channel !== channel) return;
            // Clear queued human input so pending Enter does not submit without
            // the failed file path.
            this.#inputQueue = [];
            onNotice?.({
              key: "error",
              message: cause instanceof Error ? cause.message : String(cause),
            });
            return;
          }
        }
      },
    });
    this.#drainInputQueue();
  }

  stop() {
    if (this.#observe) return;
    this.#send({ case: "stop", value: true });
  }

  #write(fn: () => void) {
    this.#writing++;
    try {
      fn();
    } finally {
      this.#writing--;
    }
  }

  #emit(state: Omit<TerminalState, "leader" | "lockedSize">) {
    this.changed({
      ...state,
      ...(this.#canObserve ? { leader: this.#leader, lockedSize: this.#lockedSize } : {}),
    });
  }

  #send(action: Action) {
    if (!this.#live || !this.#running || !this.#channel) return;
    if (this.#queue.length + Number(this.#sending) >= MAX_INPUT)
      return this.#fail(new Error("Terminal input limit reached."));
    this.#queue.push(action);
    void this.#drain();
  }

  async #sendAwait(action: Action) {
    if (!this.#live || !this.#running || !this.#channel) return;
    // Wait until any already-queued frames flush before sending sequentially.
    while (this.#live && this.#sending) {
      await new Promise<void>((resolve) => setTimeout(resolve, 4));
    }
    if (!this.#live || !this.#running || !this.#channel) return;
    this.#sending = true;
    try {
      await this.#channel.send(action);
    } catch (cause) {
      this.#fail(cause);
    } finally {
      this.#sending = false;
      if (this.#live && this.#queue.length) void this.#drain();
    }
  }

  #drainInputQueue() {
    if (this.#drainingInput) return;
    this.#drainingInput = true;
    void (async () => {
      try {
        while (this.#live && this.#inputQueue.length > 0) {
          const task = this.#inputQueue.shift();
          if (!task) break;
          if (task.kind === "paste") {
            await task.run();
          } else {
            const merged = new Uint8Array(task.totalBytes);
            let offset = 0;
            for (const chunk of task.chunks) {
              merged.set(chunk, offset);
              offset += chunk.length;
            }
            for (let at = 0; this.#live && at < merged.length; at += CHUNK) {
              await this.#sendAwait({
                case: "data",
                value: merged.subarray(at, at + CHUNK),
              });
            }
          }
        }
      } finally {
        this.#drainingInput = false;
      }
    })();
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
    this.#emit({ phase: "error", shell: "", error: String(cause) });
  }

  close() {
    this.#live = false;
    this.#running = false;
    this.#typing = false;
    this.#queue = [];
    this.#inputQueue = [];
    this.#channel?.end();
    if (this.#timer !== undefined) clearTimeout(this.#timer);
    this.#resume?.();
    this.#resume = undefined;
  }
}
