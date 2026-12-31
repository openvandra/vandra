import { create } from "@bufbuild/protobuf";
import { QueuedMessageSchema } from "@vandra/app";
import type { ComposerPart } from "agentui/native";
import { expect, test } from "nsh/test";
import {
  draftAfterQueuedEdit,
  draftAfterQueuedSave,
  isUnchangedQueuedEdit,
  shouldReleaseQueuedEdit,
} from "./queued-edit.ts";

test("isUnchangedQueuedEdit matches only the untouched initial plain text", () => {
  expect(isUnchangedQueuedEdit([{ text: "Original" }], "Original")).toBe(true);
  expect(isUnchangedQueuedEdit([{ text: "Edited" }], "Original")).toBe(false);
  expect(isUnchangedQueuedEdit([], "Original")).toBe(false);
  expect(isUnchangedQueuedEdit([{ text: "Original" }, { text: " more" }], "Original")).toBe(false);
  expect(
    isUnchangedQueuedEdit(
      [{ text: "Original", mention: { trigger: "@", id: "a", label: "a" } }],
      "Original",
    ),
  ).toBe(false);
});

test("draftAfterQueuedEdit drops untouched text and keeps revisions when leaving edit mode", () => {
  const initial: ComposerPart[] = [{ text: "Queued text" }];
  const revised: ComposerPart[] = [{ text: "Queued text revised" }];
  const spoken: ComposerPart[] = [{ text: "Voice note" }];

  expect(draftAfterQueuedEdit(initial, "Queued text")).toEqual([]);
  expect(draftAfterQueuedEdit(revised, "Queued text")).toEqual(revised);
  expect(draftAfterQueuedEdit(initial, "Queued text", spoken)).toEqual(spoken);
  expect(draftAfterQueuedEdit(revised, "Queued text", spoken)).toEqual([
    ...spoken,
    { text: "\n\n" },
    ...revised,
  ]);
});

test("draftAfterQueuedSave discards saved text but keeps revisions typed mid-save", () => {
  const initial: ComposerPart[] = [{ text: "Queued text" }];
  const submitted: ComposerPart[] = [{ text: "Updated text" }];
  const newer: ComposerPart[] = [{ text: "Updated text + more" }];

  expect(draftAfterQueuedSave(submitted, submitted, "Queued text", false)).toEqual([]);
  expect(draftAfterQueuedSave(newer, submitted, "Queued text", false)).toEqual(newer);
  expect(draftAfterQueuedSave(initial, initial, "Queued text", true)).toEqual([]);
  expect(draftAfterQueuedSave(newer, initial, "Queued text", true)).toEqual(newer);
});

test("shouldReleaseQueuedEdit waits for a synced queue mirror before releasing", () => {
  const first = create(QueuedMessageSchema, { id: 1n, text: "First" });
  const second = create(QueuedMessageSchema, { id: 2n, text: "Second" });

  expect(shouldReleaseQueuedEdit(undefined, 1n)).toBe(false);
  expect(shouldReleaseQueuedEdit([first, second], 1n)).toBe(false);
  expect(shouldReleaseQueuedEdit([second], 1n)).toBe(true);
  expect(shouldReleaseQueuedEdit([], 1n)).toBe(true);
});
