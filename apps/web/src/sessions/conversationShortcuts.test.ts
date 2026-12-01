import { expect, it, vi } from "vitest";
import { conversationShortcuts } from "./conversationShortcuts.ts";

function key(fields: Record<string, unknown> = {}) {
  return Object.assign(new Event("keydown", { cancelable: true }), {
    key: "n",
    metaKey: false,
    ctrlKey: false,
    shiftKey: false,
    altKey: false,
    isComposing: false,
    repeat: false,
    ...fields,
  });
}

it.each([true, false])("starts with the platform modifier (mac=%s)", (mac) => {
  const target = new EventTarget();
  const start = vi.fn();
  const stop = conversationShortcuts(target as Window, mac, {
    state: () => ({ modal: false, draft: false }),
    start,
    focus: vi.fn(),
  });
  const event = key(mac ? { metaKey: true } : { ctrlKey: true });
  target.dispatchEvent(event);
  expect(start).toHaveBeenCalledTimes(1);
  expect(event.defaultPrevented).toBe(true);
  target.dispatchEvent(key(mac ? { ctrlKey: true } : { metaKey: true }));
  expect(start).toHaveBeenCalledTimes(1);
  stop();
  target.dispatchEvent(key(mac ? { metaKey: true } : { ctrlKey: true }));
  target.dispatchEvent(new Event("vandra:new-conversation"));
  expect(start).toHaveBeenCalledTimes(1);
});

it("ignores composition, consumed keys, repeats and other modifier combinations", () => {
  const target = new EventTarget();
  const start = vi.fn();
  const stop = conversationShortcuts(target as Window, true, {
    state: () => ({ modal: false, draft: false }),
    start,
    focus: vi.fn(),
  });
  for (const fields of [
    { isComposing: true },
    { repeat: true },
    { shiftKey: true },
    { altKey: true },
    { key: "k" },
  ]) {
    target.dispatchEvent(key({ metaKey: true, ...fields }));
  }
  const consumed = key({ metaKey: true });
  consumed.preventDefault();
  target.dispatchEvent(consumed);
  target.dispatchEvent(new Event("compositionstart"));
  target.dispatchEvent(key({ metaKey: true }));
  target.dispatchEvent(new Event("vandra:new-conversation"));
  expect(start).not.toHaveBeenCalled();
  target.dispatchEvent(new Event("compositionend"));
  target.dispatchEvent(new Event("vandra:new-conversation"));
  expect(start).toHaveBeenCalledTimes(1);
  stop();
});

it("ignores both paths while a modal is open", () => {
  const target = new EventTarget();
  const start = vi.fn();
  const focus = vi.fn();
  const state = { modal: true, draft: false };
  const stop = conversationShortcuts(target as Window, true, { state: () => state, start, focus });
  target.dispatchEvent(key({ metaKey: true }));
  target.dispatchEvent(new Event("vandra:new-conversation"));
  expect(start).not.toHaveBeenCalled();
  expect(focus).not.toHaveBeenCalled();
  state.modal = false;
  target.dispatchEvent(new Event("vandra:new-conversation"));
  expect(start).toHaveBeenCalledTimes(1);
  stop();
});

it("focuses an existing draft on both paths without restarting it", () => {
  const target = new EventTarget();
  const start = vi.fn();
  const focus = vi.fn();
  const stop = conversationShortcuts(target as Window, true, {
    state: () => ({ modal: false, draft: true }),
    start,
    focus,
  });
  target.dispatchEvent(key({ metaKey: true }));
  target.dispatchEvent(new Event("vandra:new-conversation"));
  expect(start).not.toHaveBeenCalled();
  expect(focus).toHaveBeenCalledTimes(2);
  stop();
});
