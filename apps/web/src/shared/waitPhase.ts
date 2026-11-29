export type WaitStatus = "idle" | "pending" | "success" | "failure";
export type WaitPhase = "hidden" | "wait" | "open" | "reveal" | "ready" | "exiting" | "failed";

// A shown mark stays long enough not to flicker; it opens in the theme's
// motion-slide and fades in its motion-fade.
const shownAtLeast = 300;
const opening = 400;
const fade = 150;

// Owns presentation time only. Success and failure always come from the operation.
export class WaitPhaseController {
  #phase: WaitPhase = "hidden";
  #status: WaitStatus = "idle";
  #reduced = false;
  #succeeded = false;
  #shown = false;
  #shownAt = 0;
  #timer: ReturnType<typeof setTimeout> | undefined;
  #listeners = new Set<() => void>();

  constructor(private delay = 300) {}

  // A first connection has no stale content to show during the grace period;
  // once shown, content stays visible through every reconnect.
  get contentVisible(): boolean {
    if (this.#shown) return this.#status !== "failure";
    return this.#succeeded && ["hidden", "reveal", "ready"].includes(this.#phase);
  }

  snapshot = (): WaitPhase => this.#phase;
  subscribe = (listener: () => void) => {
    this.#listeners.add(listener);
    return () => this.#listeners.delete(listener);
  };

  update(status: WaitStatus, reduced = false, ready = true) {
    // Transport alone cannot complete the first wait while mirrors are unknown.
    if (status === "success" && !this.#succeeded && !ready) status = "pending";
    if (status === this.#status && reduced === this.#reduced) return;
    const previous = this.#status;
    this.#status = status;
    if (status === "success") this.#succeeded = true;
    this.#reduced = reduced;
    clearTimeout(this.#timer);
    if (status === "idle") return this.#set("hidden");
    if (this.#shown && status !== "failure") return this.#set("ready");
    if (status === "pending") {
      if (previous === "pending" && this.#phase === "wait") return;
      this.#set("hidden");
      this.#after(this.delay, () => {
        this.#shownAt = Date.now();
        this.#set("wait");
      });
      return;
    }
    if (
      reduced ||
      this.#phase === "hidden" ||
      this.#phase === "ready" ||
      this.#phase === "failed"
    ) {
      this.#set(status === "success" ? "ready" : "failed");
    } else if (status === "failure") {
      this.#set("exiting");
      this.#after(fade, () => this.#set("failed"));
    } else {
      const open = () => {
        this.#set("open");
        this.#after(opening, () => {
          this.#set("reveal");
          this.#after(fade, () => this.#set("ready"));
        });
      };
      this.#after(Math.max(0, shownAtLeast - (Date.now() - this.#shownAt)), open);
    }
  }

  dispose() {
    clearTimeout(this.#timer);
    this.#status = "idle";
    this.#phase = "hidden";
    this.#succeeded = false;
    this.#shown = false;
  }

  #after(ms: number, action: () => void) {
    this.#timer = setTimeout(action, ms);
  }

  #set(phase: WaitPhase) {
    this.#phase = phase;
    if (this.contentVisible) this.#shown = true;
    for (const listener of this.#listeners) listener();
  }
}
