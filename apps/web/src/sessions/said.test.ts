import { expect, test } from "vitest";
import { said } from "./said.ts";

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
