import { OptionKind } from "@vandra/app";
import { expect, it } from "vitest";
import { chosenOption, forCard } from "./promptKeys.ts";

// el stands in for an element inside the selectors it is within.
const el = (within: string[] = []) =>
  ({
    closest: (s: string) => (within.some((w) => s.includes(w)) ? {} : null),
  }) as unknown as Element;
const card = (inside: Element[] = []) =>
  ({ contains: (e: Element) => inside.includes(e) }) as unknown as Element;
const key = (k: string, mods: Partial<KeyboardEvent> = {}) =>
  ({
    key: k,
    metaKey: false,
    ctrlKey: false,
    altKey: false,
    repeat: false,
    isComposing: false,
    ...mods,
  }) as KeyboardEvent;

it("takes a key pressed on the page, not one typed or chorded", () => {
  expect(forCard(key("a"), el(), card())).toBe(true);
  expect(forCard(key("a"), el(["textarea"]), card())).toBe(false);
  expect(forCard(key("a"), el(["[contenteditable]"]), card())).toBe(false);
  expect(forCard(key("a", { metaKey: true }), el(), card())).toBe(false);
  expect(forCard(key("a", { repeat: true }), el(), card())).toBe(false);
});

it("leaves a dialog's keys to it, and takes them with focus on the card", () => {
  expect(forCard(key("1"), el(["[role=dialog]"]), card())).toBe(false);
  // Where focus moves when the card shows, as on opening its conversation.
  const inside = el();
  expect(forCard(key("a"), inside, card([inside]))).toBe(true);
  expect(forCard(key("a"), el(["input"]), card())).toBe(false);
});

it("answers by what an option does, not where it sits", () => {
  const kinds = [
    OptionKind.REJECT_AND_STOP,
    OptionKind.REJECT,
    OptionKind.UNSPECIFIED,
    OptionKind.ALLOW_ONCE,
  ];
  expect(["A", "d", "s", "y", "Escape"].map((k) => chosenOption(k, kinds))).toEqual([
    3, 1, 0, -1, -1,
  ]);
  expect(chosenOption("a", [OptionKind.REJECT])).toBe(-1);
});
