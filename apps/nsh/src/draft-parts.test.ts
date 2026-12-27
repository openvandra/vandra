import { expect, test } from "nsh/test";
import { appendDraftParts } from "./draft-parts.ts";

test("appendDraftParts separates inline drafts with a blank line and keeps attachments", () => {
  const file = { attachment: { id: "a1", name: "note.txt", kind: "file" as const } };
  expect(appendDraftParts([{ text: "Spoken" }], [{ text: "Draft" }, file])).toEqual([
    { text: "Spoken" },
    { text: "\n\n" },
    { text: "Draft" },
    file,
  ]);
  expect(appendDraftParts([{ text: "Spoken" }], [file])).toEqual([{ text: "Spoken" }, file]);
  expect(appendDraftParts([{ text: "Spoken" }], [])).toEqual([{ text: "Spoken" }]);
  expect(appendDraftParts([], [{ text: "Draft" }])).toEqual([{ text: "Draft" }]);
});
