import { describe, expect, it } from "vitest";
import type { BrowserRemoteInput } from "@/components/browser";
import { TouchGestures } from "./remoteTouch.ts";

const none = { alt: false, ctrl: false, meta: false, shift: false };
const finger = (
  action: "down" | "move" | "up",
  x: number,
  y: number,
  pointerType = "touch",
): BrowserRemoteInput => ({
  type: "pointer",
  action,
  x,
  y,
  button: action === "move" ? -1 : 0,
  buttons: action === "up" ? 0 : 1,
  clickCount: action === "move" ? 0 : 1,
  pointerType,
  modifiers: none,
});

describe("TouchGestures", () => {
  it("makes a tap a click where the finger went down", () => {
    const g = new TouchGestures();
    expect(g.take(finger("down", 50, 60))).toEqual([]);
    expect(g.take(finger("move", 53, 62))).toEqual([]);
    const out = g.take(finger("up", 53, 62));
    expect(out.map((i) => i.type === "pointer" && [i.action, i.x, i.y, i.buttons])).toEqual([
      ["move", 50, 60, 0],
      ["down", 50, 60, 1],
      ["up", 50, 60, 0],
    ]);
  });

  it("scrolls by a drag, the page following the finger, and clicks nothing", () => {
    const g = new TouchGestures();
    g.take(finger("down", 100, 300));
    expect(g.take(finger("move", 100, 280))).toEqual([
      { type: "wheel", x: 100, y: 300, deltaX: 0, deltaY: 20, deltaMode: 0, modifiers: none },
    ]);
    expect(g.take(finger("move", 100, 270))).toMatchObject([{ type: "wheel", deltaY: 10 }]);
    expect(g.take(finger("up", 100, 270))).toEqual([]);
  });

  it("drags with the button held after a long press, and clicks nothing", () => {
    let now = 0;
    const g = new TouchGestures(() => now);
    g.take(finger("down", 20, 30));
    now = 600;
    const pressed = g.take(finger("move", 60, 30));
    expect(pressed.map((i) => i.type === "pointer" && [i.action, i.x, i.buttons])).toEqual([
      ["move", 20, 0],
      ["down", 20, 1],
      ["move", 60, 1],
    ]);
    expect(g.take(finger("move", 90, 40))).toMatchObject([
      { type: "pointer", action: "move", x: 90, buttons: 1, pointerType: "mouse" },
    ]);
    expect(g.take(finger("up", 90, 40))).toMatchObject([
      { type: "pointer", action: "up", x: 90, buttons: 0, button: 0 },
    ]);
  });

  it("leaves a mouse as it is", () => {
    const g = new TouchGestures();
    const press = finger("down", 1, 2, "mouse");
    expect(g.take(press)).toEqual([press]);
  });
});
