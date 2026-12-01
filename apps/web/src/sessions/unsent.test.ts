import { create } from "@bufbuild/protobuf";
import { QueuedMessageSchema, SentMessageSchema } from "@vandra/app";
import { expect, it } from "vitest";
import type { Unsent } from "../node/keptCommands.ts";
import { pendingUnsent, settledSentIds, shownStarting, shownUnsent } from "./unsent.ts";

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

it("settles only from durable Node outcomes", () => {
  const sent = [create(SentMessageSchema, { sender: "device", sentId: "removed" })];
  expect([...settledSentIds(sent, "device")]).toEqual(["removed"]);
});

it("shows a starting message once when its turn arrives before its queue is cleared", () => {
  const starting = create(QueuedMessageSchema, { text: "look", sentId: "sent", sender: "device" });
  expect(shownStarting(starting, [])).toBe(starting);
  expect(shownStarting(starting, [{ sentId: "other", sender: "device" }])).toBe(starting);
  expect(shownStarting(starting, [{ sentId: "sent", sender: "other-device" }])).toBe(starting);
  expect(shownStarting(starting, [{ sentId: "sent", sender: "device" }])).toBeUndefined();
});
