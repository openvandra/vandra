import { BrowserQuality } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { browserInput, browserQuality } from "./remoteInput.ts";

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

  it("sends typed text as committed input", () => {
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

describe("browserQuality", () => {
  it("asks the Node for each picture by its own value, none left unsaid", () => {
    const values = (["auto", "save-data", "sharp"] as const).map(browserQuality);
    expect(new Set(values).size).toBe(3);
    expect(values).not.toContain(BrowserQuality.UNSPECIFIED);
  });
});
