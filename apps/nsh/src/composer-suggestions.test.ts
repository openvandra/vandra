import { expect, test } from "nsh/test";
import { composerMessage, sentComposerMessage } from "./composer-suggestions.ts";

test("mention submission preserves the reference identity instead of its display label", () => {
  const reference =
    '<vandra-ref uri="vandra://networks/synthetic/nodes/node/sessions/session" title="A &amp; B" />';
  expect(
    composerMessage([
      { mention: { trigger: "@", id: reference, label: "Renamed conversation" } },
      { text: " " },
      { mention: { trigger: "@", id: "src/one.ts", label: "one.ts" } },
      { text: " " },
      { mention: { trigger: "/", id: "harvest", label: "Harvest" } },
    ]),
  ).toBe(`${reference} @src/one.ts /harvest`);
});

test("sentComposerMessage clears whitespace-only text while preserving non-blank text", () => {
  expect(sentComposerMessage([{ text: "\n" }])).toBe("");
  expect(sentComposerMessage([{ text: "  \n  " }])).toBe("");
  expect(sentComposerMessage([{ text: " look " }])).toBe(" look ");
});
