import { describe, expect, it } from "vitest";
import { browserInput } from "./remoteInput.ts";

const none = { alt: false, ctrl: false, meta: false, shift: false };

describe("browserInput", () => {
  it("sends a right click with its modifiers to the page", () => {
    const k = browserInput({
      type: "pointer",
      action: "down",
      x: 3,
      y: 4,
      button: 2,
      buttons: 2,
      clickCount: 1,
      pointerType: "mouse",
      modifiers: { ...none, shift: true, meta: true },
    })?.kind;
    expect(k?.case).toBe("pointer");
    expect(k?.value).toMatchObject({ type: "down", button: "right", modifiers: 12 });
  });

  it("commits an input method's text once, and drops a cancelled composition", () => {
    const update = browserInput({ type: "composition", action: "update", text: "ni" })?.kind;
    expect(update).toMatchObject({ case: "composition", value: { text: "ni", selectionEnd: 2 } });
    const end = browserInput({ type: "composition", action: "end", text: "你" })?.kind;
    expect(end).toEqual({ case: "text", value: "你" });
    const cancelled = browserInput({ type: "composition", action: "end", text: "" })?.kind;
    expect(cancelled).toMatchObject({ case: "composition", value: { text: "" } });
  });

  it("keeps paste separate from committed input so page paste handlers run", () => {
    expect(browserInput({ type: "paste", text: "pasted" })?.kind).toEqual({
      case: "clipboard",
      value: "pasted",
    });
    expect(browserInput({ type: "text", text: "typed" })?.kind).toEqual({
      case: "text",
      value: "typed",
    });
  });

  it("scrolls by pixels however the wheel counts", () => {
    const k = browserInput({
      type: "wheel",
      x: 0,
      y: 0,
      deltaX: 0,
      deltaY: 3,
      deltaMode: 1,
      modifiers: none,
    })?.kind;
    expect(k).toMatchObject({ case: "wheel", value: { deltaY: 120 } });
  });
});
