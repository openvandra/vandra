import { expect, test } from "vitest";
import { filesAt, said, sentText, userMessageParts } from "./said.ts";

test("quotes file mentions with whitespace and leaves other mentions unchanged", () => {
  expect(said([{ type: "mention", trigger: "@", id: "a", label: "src/a.ts" }])).toBe("@src/a.ts");
  expect(said([{ type: "mention", trigger: "@", id: "a", label: "my dir/a b.ts" }])).toBe(
    '@"my dir/a b.ts"',
  );
  expect(said([{ type: "mention", trigger: "/", id: "a", label: "some command" }])).toBe(
    "/some command",
  );
});

test("sends a conversation as the tag its mention holds, beside a file's path", () => {
  const tag = `<vandra-ref uri="vandra://networks/${"a".repeat(52)}/nodes/${"b".repeat(26)}/sessions/${"c".repeat(26)}" title="Fix parser"/>`;
  expect(
    said([
      "Compare ",
      { type: "mention", trigger: "@", id: tag, label: "Fix parser" },
      " with ",
      { type: "mention", trigger: "@", id: "src/a.ts", label: "src/a.ts" },
    ]),
  ).toBe(`Compare ${tag} with @src/a.ts`);
});

test("keeps text and link addresses and leaves attachments out", () => {
  expect(said([{ type: "link", url: "https://example.test/file" }])).toBe(
    "https://example.test/file",
  );
  expect(said([{ type: "attachment", id: "a", name: "notes.txt" }])).toBe("");
  expect(said(["Read ", { type: "mention", trigger: "@", id: "a", label: "src/a.ts" }])).toBe(
    "Read @src/a.ts",
  );
});

test("keeps quoted text as a blockquote without its origin metadata", () => {
  expect(
    said([
      { type: "quote", text: "First line\n\nLast line", id: "origin", source: "Answer" },
      "Explain this.",
    ]),
  ).toBe("> First line\n> \n> Last line\n\nExplain this.");
});

test("clears whitespace-only text and resets file offsets for file-only messages", () => {
  const chip = { type: "attachment" as const, id: "a", name: "shot.png" };
  expect(sentText([chip, "\n"])).toBe("");
  expect(sentText(["\n", chip, "  "])).toBe("");
  expect(filesAt(["\n", chip]).size).toBe(0);
  expect(sentText([" look ", chip])).toBe(" look ");
  expect(filesAt([" look ", chip]).get("a")).toBe(6);
});

test("treats whitespace-only user messages as image-only with all images above", () => {
  const inline = { blob: "b1", at: 1 };
  const row = { blob: "b2" };
  expect(userMessageParts("\n", [row])).toEqual({ text: "", inText: [], above: [row] });
  expect(userMessageParts(" \n ", [inline, row])).toEqual({
    text: "",
    inText: [],
    above: [inline, row],
  });
  expect(userMessageParts("look", [inline, row])).toEqual({
    text: "look",
    inText: [inline],
    above: [row],
  });
});
