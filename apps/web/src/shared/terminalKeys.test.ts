import { expect, it } from "vitest";
import { modifiedText, modifiers, terminalKey } from "./terminalKeys.ts";

it("combines latched modifiers with committed text and preserves pasted text", () => {
  expect(modifiedText("c", modifiers.Ctrl)).toBe("\x03");
  expect(modifiedText("x", modifiers.Alt | modifiers.Ctrl)).toBe("\x1b\x18");
  expect(modifiedText("1", modifiers.Shift)).toBe("!");
  expect(modifiedText(" ", modifiers.Ctrl)).toBe("\0");
  expect(modifiedText("中文", modifiers.Ctrl)).toBe("中文");
});

it("sends VT keys in normal and application cursor mode", () => {
  expect(terminalKey("↑", 0, true)).toBe("\x1bOA");
  expect(terminalKey("↑", 0, false)).toBe("\x1b[A");
  expect(terminalKey("→", modifiers.Ctrl | modifiers.Shift, true)).toBe("\x1b[1;6C");
  expect(terminalKey("Tab", modifiers.Shift, false)).toBe("\x1b[Z");
  expect(terminalKey("F1", 0, false)).toBe("\x1bOP");
  expect(terminalKey("F12", modifiers.Alt, false)).toBe("\x1b[24;3~");
  expect(terminalKey("Backspace", modifiers.Ctrl, false)).toBe("\b");
  expect(terminalKey("Enter", 0, true)).toBe("\r");
});
