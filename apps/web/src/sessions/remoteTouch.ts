import type { BrowserRemoteInput } from "@/components/browser";

// slop is how far a finger moves before a touch is a drag, in CSS pixels.
const slop = 10;
// hold is how long a finger stays before a drag of it is a mouse's, in
// milliseconds.
const hold = 500;

type Pointer = Extract<BrowserRemoteInput, { type: "pointer" }>;

// TouchGestures turns a finger on a remote page into what a mouse does
// there, as a page that knows no touch takes it: a tap is a click, a
// drag scrolls, and a drag after a long press drags with the button held,
// as a mouse moves what it drags. Other input passes as it is.
export class TouchGestures {
  #down:
    | { start: Pointer; at: number; x: number; y: number; moving?: "scroll" | "drag" }
    | undefined;

  constructor(private readonly now: () => number = () => performance.now()) {}

  take(input: BrowserRemoteInput): BrowserRemoteInput[] {
    if (input.type !== "pointer" || input.pointerType !== "touch") return [input];
    const down = this.#down;
    switch (input.action) {
      case "down":
        this.#down = { start: input, at: this.now(), x: input.x, y: input.y };
        return [];
      case "move": {
        if (!down) return [];
        if (!down.moving && Math.hypot(input.x - down.start.x, input.y - down.start.y) < slop)
          return [];
        const mouse = { ...input, pointerType: "mouse" };
        if (!down.moving) {
          down.moving = this.now() - down.at >= hold ? "drag" : "scroll";
          if (down.moving === "drag") {
            const at = { ...down.start, pointerType: "mouse" };
            return [
              { ...at, action: "move", button: -1, buttons: 0, clickCount: 0 },
              { ...at, action: "down", button: 0, buttons: 1, clickCount: 1 },
              { ...mouse, button: -1, buttons: 1 },
            ];
          }
        }
        if (down.moving === "drag") return [{ ...mouse, button: -1, buttons: 1 }];
        const deltaX = down.x - input.x;
        const deltaY = down.y - input.y;
        down.x = input.x;
        down.y = input.y;
        // Where the finger went down: what is under it scrolls.
        return [
          {
            type: "wheel",
            x: down.start.x,
            y: down.start.y,
            deltaX,
            deltaY,
            deltaMode: 0,
            modifiers: input.modifiers,
          },
        ];
      }
      case "up": {
        this.#down = undefined;
        if (down?.moving === "drag")
          return [{ ...input, pointerType: "mouse", button: 0, buttons: 0, clickCount: 1 }];
        if (!down || down.moving) return [];
        const at = { ...down.start, pointerType: "mouse" };
        return [
          { ...at, action: "move", button: -1, buttons: 0, clickCount: 0 },
          { ...at, action: "down", button: 0, buttons: 1, clickCount: down.start.clickCount || 1 },
          { ...at, action: "up", button: 0, buttons: 0, clickCount: down.start.clickCount || 1 },
        ];
      }
    }
  }
}
