import { fromBinary } from "@bufbuild/protobuf";
import type { FeedEntry, Remote } from "@openvandra/keywire/state";
import { type Event, EventSchema } from "./gen/vandra/app/v1/events_pb.ts";

export * from "./gen/vandra/app/v1/events_pb.ts";

// EVENTS is the feed of a Node's events.
export const EVENTS = "events";

// eventOf is the event entry holds; its seq and time are the entry's.
export function eventOf(entry: FeedEntry): Event {
  const e = fromBinary(EventSchema, entry.data);
  e.seq = entry.seq;
  e.atMs = BigInt(entry.timeMs);
  return e;
}

// followEvents hands on each event of the Node from now on, until the
// returned function is called. What the feed held when it started, or
// when it was made anew (a new store), is passed over: the reader reads
// state for that. Across a lost connection or a stall the subscription
// resumes from its cursor, so what happened meanwhile is still handed on;
// if the feed dropped entries past the cursor or reset after initial sync,
// onGap is called so the reader can recover from state.
export function followEvents(
  client: Pick<Remote, "feed" | "remove">,
  on: (e: Event) => void,
  onGap?: () => void,
): () => void {
  let live = false;
  let seen = false;
  const sub = client.feed(EVENTS, {
    reset() {
      live = false;
      if (seen) onGap?.();
    },
    entries(entries, _cursor, { missed, synced }) {
      if (live && missed > 0n) onGap?.();
      if (live) for (const entry of entries) on(eventOf(entry));
      if (synced) {
        live = true;
        seen = true;
      }
    },
  });
  return () => client.remove(sub);
}
