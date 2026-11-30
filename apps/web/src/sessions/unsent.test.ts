import { create } from "@bufbuild/protobuf";
import { QueuedMessageSchema } from "@vandra/app";
import { expect, it } from "vitest";
import type { Unsent } from "../node/keptCommands.ts";
import { pendingUnsent, shownSentIds, shownStarting, shownUnsent } from "./unsent.ts";

const u = (id: string, more: Partial<Unsent> = {}): Unsent => ({
  id,
  sentId: `sent-${id}`,
  taken: false,
  session: "s",
  text: id,
  attachments: [],
  waiting: [],
  atMs: 0,
  stale: false,
  ...more,
});

it("shows a message on its way in the conversation, and one waiting on the reader apart", () => {
  const all = [
    u("going"),
    u("old", { stale: true }),
    u("refused", { rejected: "no" }),
    u("other", { session: "t" }),
  ];
  expect(pendingUnsent(all, "s").map((x) => x.id)).toEqual(["going"]);
  expect(shownUnsent(all, "s").map((x) => x.id)).toEqual(["old", "refused"]);
});

it("keeps a message the Node took as sent until the Node shows it", () => {
  const taken = u("taken", { taken: true });
  expect(pendingUnsent([taken], "s").map((x) => x.id)).toEqual(["taken"]);
  expect(pendingUnsent([taken], "s", new Set(["sent-taken"]))).toEqual([]);
  // Nor shown twice when the Node shows it before it answers.
  expect(pendingUnsent([u("going")], "s", new Set(["sent-going"]))).toEqual([]);
});

it("finds the messages the Node shows on its queue and turns", () => {
  const q = (sentId: string) => create(QueuedMessageSchema, { sentId });
  const queue = { entries: [q("queued"), q("")], starting: q("starting"), steering: [q("steer")] };
  const shown = shownSentIds(queue, [{ sentId: "turn" }, { sentId: "" }]);
  expect([...shown].sort()).toEqual(["queued", "starting", "steer", "turn"]);
});

it("keeps the copy available while the queue hands a message to a turn", () => {
  const taken = u("taken", { taken: true });
  const queue = {
    entries: [],
    starting: create(QueuedMessageSchema, { sentId: taken.sentId }),
    steering: [],
  };
  expect(pendingUnsent([taken], "s", shownSentIds(queue, []))).toEqual([]);
  queue.starting = create(QueuedMessageSchema);
  expect(pendingUnsent([taken], "s", shownSentIds(queue, []))).toEqual([taken]);
  expect(pendingUnsent([taken], "s", shownSentIds(queue, [{ sentId: taken.sentId }]))).toEqual([]);
});

it("shows a starting message once when its turn arrives before its queue is cleared", () => {
  const starting = create(QueuedMessageSchema, { text: "look", sentId: "sent" });
  expect(shownStarting(starting, [])).toBe(starting);
  expect(shownStarting(starting, [{ sentId: "other" }])).toBe(starting);
  expect(shownStarting(starting, [{ sentId: "sent" }])).toBeUndefined();
});
