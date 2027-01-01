import { create } from "@bufbuild/protobuf";
import { agentUri, formatRef, QueuedMessageSchema, sessionUri } from "@vandra/app";
import type { ComposerPart } from "agentui/native";
import { expect, test } from "nsh/test";
import { composerMessage } from "./composer-suggestions.ts";
import {
  draftAfterQueuedEdit,
  draftAfterQueuedSave,
  isUnchangedQueuedEdit,
  queuedEditParts,
  sameParts,
  shouldReleaseQueuedEdit,
} from "./queued-edit.ts";

function sessionRef(id: string, title: string) {
  const uri = sessionUri(
    new Uint8Array(32),
    "0123456789abcdef0123456789abcdef",
    `${id.repeat(25)}a`,
  );
  return formatRef("ref", { uri, title });
}

test("queuedEditParts turns vandra-ref and vandra-start tags into atomic mention chips", () => {
  const first = sessionRef("a", "Release & QA");
  const second = sessionRef("b", "Release & QA");
  const start = formatRef("start", {
    uri: agentUri(new Uint8Array(32), "0123456789abcdef0123456789abcdef", "claude"),
    model: "claude-sonnet-4-6",
  });
  const text = `Check ${first} and ${second} then ${start}`;
  const parts = queuedEditParts(text);

  expect(parts).toEqual([
    { text: "Check " },
    { mention: { trigger: "@", id: first, label: "Release & QA" } },
    { text: " and " },
    { mention: { trigger: "@", id: second, label: "Release & QA" } },
    { text: " then " },
    { mention: { trigger: "@", id: start, label: "claude-sonnet-4-6" } },
  ]);
  expect(composerMessage(parts)).toBe(text);

  // Deleting the first duplicate chip keeps the second verbatim, and adding a new @ mention works.
  const updated: ComposerPart[] = [
    parts[0]!,
    parts[2]!,
    parts[3]!,
    { text: " " },
    { mention: { trigger: "@", id: "src/app.ts", label: "app.ts" } },
  ];
  expect(composerMessage(updated)).toBe(`Check  and ${second} @src/app.ts`);
});

test("isUnchangedQueuedEdit compares structured text and mention parts", () => {
  const ref = sessionRef("a", "Guide");
  const initial = queuedEditParts(`See ${ref}`);
  expect(isUnchangedQueuedEdit(queuedEditParts(`See ${ref}`), initial)).toBe(true);
  expect(isUnchangedQueuedEdit([{ text: "See " }], initial)).toBe(false);
  expect(isUnchangedQueuedEdit([...initial, { text: " now" }], initial)).toBe(false);
  expect(isUnchangedQueuedEdit([{ text: "See @Guide" }], initial)).toBe(false);
});

test("draftAfterQueuedEdit drops untouched parts and defers submitted text while a save is pending", () => {
  const ref = sessionRef("a", "Guide");
  const initial = queuedEditParts(`Review ${ref}`);
  const revised: ComposerPart[] = [...initial, { text: " carefully" }];
  const newer: ComposerPart[] = [...revised, { text: " please" }];
  const spoken: ComposerPart[] = [{ text: "Voice note" }];

  expect(draftAfterQueuedEdit(initial, initial)).toEqual([]);
  expect(draftAfterQueuedEdit(revised, initial)).toEqual(revised);
  expect(draftAfterQueuedEdit(initial, initial, { typed: initial, spoken })).toEqual(spoken);
  expect(draftAfterQueuedEdit(revised, initial, { typed: revised, spoken })).toEqual([
    ...spoken,
    { text: "\n\n" },
    ...revised,
  ]);

  // While save is pending, do not eagerly recover the submitted revision; keep only newer edits.
  const revisedCopy: ComposerPart[] = revised.map((part) =>
    part.mention ? { mention: { ...part.mention } } : { ...part },
  );
  expect(sameParts(revisedCopy, revised)).toBe(true);
  expect(draftAfterQueuedEdit(revised, initial, { typed: revised, pending: true })).toEqual([]);
  expect(draftAfterQueuedEdit(revisedCopy, initial, { typed: revised, pending: true })).toEqual([]);
  expect(draftAfterQueuedEdit(newer, initial, { typed: revised, pending: true })).toEqual(newer);
  expect(draftAfterQueuedEdit(initial, initial, { typed: initial, spoken, pending: true })).toEqual(
    [],
  );
  expect(draftAfterQueuedEdit(revised, initial, { typed: revised, spoken, pending: true })).toEqual(
    revised,
  );
});

test("draftAfterQueuedSave discards saved text but keeps revisions typed mid-save", () => {
  const initial: ComposerPart[] = [{ text: "Queued text" }];
  const submitted: ComposerPart[] = [{ text: "Updated text" }];
  const submittedCopy: ComposerPart[] = [{ text: "Updated text" }];
  const newer: ComposerPart[] = [{ text: "Updated text + more" }];

  expect(draftAfterQueuedSave(submitted, submitted, initial, false)).toEqual([]);
  expect(draftAfterQueuedSave(submittedCopy, submitted, initial, false)).toEqual([]);
  expect(draftAfterQueuedSave(newer, submitted, initial, false)).toEqual(newer);
  expect(draftAfterQueuedSave(initial, initial, initial, true)).toEqual([]);
  expect(draftAfterQueuedSave(newer, initial, initial, true)).toEqual(newer);
});

test("shouldReleaseQueuedEdit waits for a synced queue mirror before releasing", () => {
  const first = create(QueuedMessageSchema, { id: 1n, text: "First" });
  const second = create(QueuedMessageSchema, { id: 2n, text: "Second" });

  expect(shouldReleaseQueuedEdit(undefined, 1n)).toBe(false);
  expect(shouldReleaseQueuedEdit([first, second], 1n)).toBe(false);
  expect(shouldReleaseQueuedEdit([second], 1n)).toBe(true);
  expect(shouldReleaseQueuedEdit([], 1n)).toBe(true);
});
