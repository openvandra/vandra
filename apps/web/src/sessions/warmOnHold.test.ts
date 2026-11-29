import { afterEach, expect, test, vi } from "vitest";
import { warmAfterMs, warmOnHold } from "./warmOnHold.ts";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

// A node of the composer: control says it is one of its buttons.
class Node {
  constructor(readonly control = false) {}
  closest(selector: string) {
    return selector.startsWith("button") && this.control ? this : null;
  }
}

function setup() {
  vi.useFakeTimers();
  vi.stubGlobal("Element", Node);
  vi.stubGlobal("window", new EventTarget());
  vi.stubGlobal("document", { activeElement: null });
  const composer = new EventTarget() as HTMLElement;
  const warm = vi.fn();
  warmOnHold(composer, warm);
  const touch = (type: string, target: unknown, x = 0) => {
    const event = Object.assign(new Event(type), {
      pointerType: "touch",
      isPrimary: true,
      pointerId: 1,
      clientX: x,
      clientY: 0,
    });
    Object.defineProperty(event, "target", { value: target });
    (type === "pointerdown" ? composer : window).dispatchEvent(event);
  };
  return { warm, touch };
}

test("a finger held still on the composer opens the microphone; a tap does not", () => {
  const { warm, touch } = setup();
  touch("pointerdown", new Node());
  vi.advanceTimersByTime(warmAfterMs / 2);
  touch("pointerup", null);
  vi.advanceTimersByTime(warmAfterMs);
  expect(warm).not.toHaveBeenCalled();

  touch("pointerdown", new Node());
  vi.advanceTimersByTime(warmAfterMs);
  expect(warm).toHaveBeenCalledTimes(1);
});

test("a finger that moves, or holds a control, does not open it", () => {
  const { warm, touch } = setup();
  touch("pointerdown", new Node());
  touch("pointermove", null, 40);
  vi.advanceTimersByTime(warmAfterMs);
  touch("pointerdown", new Node(true));
  vi.advanceTimersByTime(warmAfterMs);
  expect(warm).not.toHaveBeenCalled();
});
