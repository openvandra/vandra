import { create } from "@bufbuild/protobuf";
import { ItemSchema, SessionSchema, SessionState } from "@vandra/app";
import { expect, test } from "vitest";
import {
  appendGuestTranscript,
  guestConversationRows,
  prependGuestTranscript,
} from "./guestTranscript.ts";

test("a long guest log stays bounded with correct offsets when tailing and paging back", () => {
  const epoch = new Uint8Array([1]);
  const batch = Array.from({ length: 4500 }, (_, i) => new Uint8Array([i % 256]));
  const view = appendGuestTranscript({ entries: [], base: 100n, epoch }, batch);
  expect(view.entries).toHaveLength(4000);
  expect(view.base).toBe(600n);
  expect(view.entries[0]).toBe(batch[500]);
  const earlier = prependGuestTranscript(view, {
    epoch: new Uint8Array(16),
    offset: 400n,
    entries: batch.slice(0, 200),
  });
  expect(earlier).toBe(view);
  const short = { ...view, entries: view.entries.slice(-200) };
  const back = prependGuestTranscript(short, {
    epoch: new Uint8Array(16),
    offset: 400n,
    entries: batch.slice(0, 200),
  });
  expect(back.base).toBe(400n);
  expect(earlier.entries).toHaveLength(4000);
  expect(back.entries[200]).toBe(short.entries[0]);
});

test("a new running turn does not mark an earlier completed answer as running", () => {
  const session = create(SessionSchema, { state: SessionState.RUNNING });
  const answer = create(ItemSchema, {
    id: "completed",
    kind: { case: "agent", value: { text: "Completed answer" } },
  });
  const epoch = new Uint8Array([1]);
  expect(guestConversationRows([answer], [], session, undefined, 0n, epoch).at(-1)).toMatchObject({
    kind: "turn",
    state: "done",
  });
  const live = create(ItemSchema, {
    id: "live",
    kind: { case: "agent", value: { text: "Working" } },
  });
  expect(
    guestConversationRows([answer], [live], session, undefined, 0n, epoch).at(-1),
  ).toMatchObject({
    kind: "turn",
    state: "running",
  });
});
