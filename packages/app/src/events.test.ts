import { create, toBinary } from "@bufbuild/protobuf";
import type { FeedHandler, Remote } from "@openvandra/keywire/state";
import { expect, test } from "vitest";
import { EventSchema, followEvents } from "./events.ts";

const entry = (seq: number, session: string) => ({
  seq: BigInt(seq),
  timeMs: 1000 + seq,
  data: toBinary(EventSchema, create(EventSchema, { type: "turn.ended", session })),
});
const at = (seq: number) => ({ epoch: new Uint8Array(16), seq: BigInt(seq) });

test("events follow from now on, and on across a reconnect, but not a new feed's past", () => {
  let handler: FeedHandler | undefined;
  let removed = false;
  const client = {
    feed: (_: string, h: FeedHandler) => {
      handler = h;
      return {};
    },
    remove: () => {
      removed = true;
    },
  } as unknown as Pick<Remote, "feed" | "remove">;
  const got: string[] = [];
  let gaps = 0;
  const stop = followEvents(
    client,
    (e) => got.push(`${e.session}@${e.seq}`),
    () => {
      gaps++;
    },
  );
  const h = handler as FeedHandler;
  // What it held before: passed over, up to where it caught up.
  h.reset?.(new Uint8Array(16));
  h.entries([entry(1, "old")], at(1), { missed: 0n, synced: false });
  h.entries([entry(2, "old")], at(2), { missed: 0n, synced: true });
  h.entries([entry(3, "a")], at(3), { missed: 0n, synced: true });
  // Resumed from its cursor after a lost connection: still news.
  h.entries([entry(4, "b"), entry(5, "c")], at(5), { missed: 2n, synced: true });
  // A new store: its feed's past is not news, and signals a gap.
  h.reset?.(new Uint8Array(16).fill(1));
  h.entries([entry(1, "replayed")], at(1), { missed: 0n, synced: true });
  h.entries([entry(2, "d")], at(2), { missed: 0n, synced: true });
  expect(got).toEqual(["a@3", "b@4", "c@5", "d@2"]);
  expect(gaps).toBe(2);
  stop();
  expect(removed).toBe(true);
});
