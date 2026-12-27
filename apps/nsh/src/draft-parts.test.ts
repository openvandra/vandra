import { expect, test } from "nsh/test";
import { appendDraftParts, draftAfterEdit } from "./draft-parts.ts";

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

test("a voice-only edit keeps typed words and restores speech only before enqueue", () => {
  const typed = [{ text: "Unsent edit" }];
  const spoken = [{ text: "Spoken" }];
  const newer = [{ text: "Still editing" }];
  expect(draftAfterEdit(typed, { typed, spoken })).toEqual([...spoken, { text: "\n\n" }, ...typed]);
  expect(draftAfterEdit(typed, { typed, spoken, queued: true })).toEqual(typed);
  expect(draftAfterEdit(newer, { typed, spoken, queued: true })).toEqual(newer);
  expect(draftAfterEdit(typed, { typed, queued: true })).toEqual([]);
  expect(draftAfterEdit(newer, { typed, queued: true })).toEqual(newer);
});
