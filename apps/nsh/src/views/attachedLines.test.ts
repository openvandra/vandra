import { expect, test } from "nsh/test";
import { stripAttachedLines } from "./attachedLines.ts";

test("stripAttachedLines removes echoed attached paths and blank separator lines", () => {
  const files = [{ name: "first.jpg" }, { name: "second.png" }];
  expect(
    stripAttachedLines(
      "Look at these\n\n[Attached: /tmp/uploads/first.jpg]\n[Attached: /tmp/uploads/second.png]",
      files,
    ),
  ).toBe("Look at these");
  expect(stripAttachedLines("[Attached: /tmp/uploads/first.jpg]", files)).toBe("");
});

test("stripAttachedLines leaves unrelated markers and plain text intact", () => {
  expect(
    stripAttachedLines("Keep\n\n[Attached: /tmp/uploads/other.png]", [{ name: "first.jpg" }]),
  ).toBe("Keep\n\n[Attached: /tmp/uploads/other.png]");
  expect(stripAttachedLines("Plain text\n", [{ name: "first.jpg" }])).toBe("Plain text\n");
  expect(stripAttachedLines("[Attached: /tmp/uploads/first.jpg]", [])).toBe(
    "[Attached: /tmp/uploads/first.jpg]",
  );
});
