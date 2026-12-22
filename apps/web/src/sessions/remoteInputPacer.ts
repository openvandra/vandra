import type { BrowserInput } from "@vandra/app";

// PacerClock is when held input may go: at the display's next frame, or
// soon where the page is hidden and has none.
export type PacerClock = {
  now(): number;
  frame(go: () => void): () => void;
};

const hiddenFrame = 16;

// frameMs is the least time between two moves: a display frame.
const frameMs = 16;

const displayClock: PacerClock = {
  now: () => performance.now(),
  frame: (go) => {
    if (document.visibilityState === "visible") {
      const id = requestAnimationFrame(go);
      return () => cancelAnimationFrame(id);
    }
    const id = setTimeout(go, hiddenFrame);
    return () => clearTimeout(id);
  },
};

// PacerStats count what became of input, for measuring it.
export type PacerStats = {
  // events came in; sent went out; merged were folded into a later one.
  events: number;
  sent: number;
  merged: number;
  // held are display frames a move waited for sends before it to go.
  held: number;
  // drainMs is how long a send takes to be taken, on average.
  drainMs: number;
};

// mergeInput folds next into held where the Node would fold them, as
// mergeBrowserInput does: a move into a move of the same buttons and
// modifiers, a wheel into a wheel at the same point with the same
// modifiers. A button's press or release is never folded.
export function mergeInput(held: BrowserInput, next: BrowserInput): boolean {
  const h = held.kind;
  const n = next.kind;
  if (h.case === "pointer" && n.case === "pointer") {
    const a = h.value;
    const b = n.value;
    if (
      a.type !== "move" ||
      b.type !== "move" ||
      a.buttons !== b.buttons ||
      a.modifiers !== b.modifiers
    )
      return false;
    held.kind = next.kind;
    return true;
  }
  if (h.case === "wheel" && n.case === "wheel") {
    const a = h.value;
    const b = n.value;
    if (a.x !== b.x || a.y !== b.y || a.modifiers !== b.modifiers) return false;
    a.deltaX += b.deltaX;
    a.deltaY += b.deltaY;
    return true;
  }
  return false;
}

// paced are the inputs that only say where the pointer is or how far it
// scrolled: a newer one stands for those before it.
function paced(input: BrowserInput): boolean {
  const k = input.kind;
  return (k.case === "pointer" && k.value.type === "move") || k.case === "wheel";
}

// InputPacer sends a page's input in order, holding moves and wheel
// scrolling to one a display frame and while sends before them have not
// been taken: only the newest move, and the scrolling summed, wait. The
// first after a quiet frame goes at once. Any
// other input goes at once, after what is held, and is never dropped.
export class InputPacer {
  readonly stats: PacerStats = { events: 0, sent: 0, merged: 0, held: 0, drainMs: 0 };
  #held: BrowserInput | undefined;
  #cancel: (() => void) | undefined;
  #inflight = 0;
  #closed = false;
  // paced is when a move or scrolling last went.
  #lastPaced = Number.NEGATIVE_INFINITY;

  constructor(
    private readonly send: (input: BrowserInput) => Promise<void>,
    private readonly clock: PacerClock = displayClock,
  ) {}

  push(input: BrowserInput): void {
    if (this.#closed) return;
    this.stats.events++;
    if (!paced(input)) {
      this.#flush();
      this.#send(input);
      return;
    }
    if (this.#held && mergeInput(this.#held, input)) {
      this.stats.merged++;
      return;
    }
    this.#flush();
    // The first after a quiet frame goes at once; those that follow it
    // within the frame wait for it.
    if (this.#inflight === 0 && this.clock.now() - this.#lastPaced >= frameMs) {
      this.#lastPaced = this.clock.now();
      this.#send(input);
      return;
    }
    this.#held = input;
    this.#schedule();
  }

  close(): void {
    this.#closed = true;
    this.#cancel?.();
    this.#cancel = undefined;
    this.#held = undefined;
  }

  #schedule(): void {
    this.#cancel ??= this.clock.frame(() => {
      this.#cancel = undefined;
      if (!this.#held) return;
      // Sends not yet taken mean the way is full: the newest waits.
      if (this.#inflight > 0) {
        this.stats.held++;
        return;
      }
      this.#flush();
    });
  }

  #flush(): void {
    const held = this.#held;
    if (!held) return;
    this.#held = undefined;
    this.#cancel?.();
    this.#cancel = undefined;
    this.#lastPaced = this.clock.now();
    this.#send(held);
  }

  #send(input: BrowserInput): void {
    this.stats.sent++;
    this.#inflight++;
    const at = this.clock.now();
    const done = () => {
      this.#inflight--;
      this.stats.drainMs += (this.clock.now() - at - this.stats.drainMs) / 8;
      if (this.#held && !this.#closed) this.#schedule();
    };
    this.send(input).then(done, done);
  }
}
