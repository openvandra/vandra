import type { Remote } from "@bowl42/keywire/state";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  type EventCursor,
  type EventPage,
  EventPageSchema,
  ReadEventsSchema,
  WatchEventsSchema,
} from "./gen/vandra/app/v1/events_pb.ts";

export * from "./gen/vandra/app/v1/events_pb.ts";

// watchEvents answers with the events after cursor that pass filter, once
// there are some or timeoutMs passes; without a cursor, from now on.
export async function watchEvents(
  client: Pick<Remote, "query">,
  cursor: EventCursor | undefined,
  filter: { types?: string[]; subjects?: string[]; projects?: string[] },
  opts: { timeoutMs?: number; signal?: AbortSignal } = {},
): Promise<EventPage> {
  const read = create(ReadEventsSchema, { filter, ...(cursor ? { cursor } : {}) });
  const args = create(WatchEventsSchema, { read, timeoutMs: opts.timeoutMs ?? 0 });
  const answer = await client.query("events.watch", toBinary(WatchEventsSchema, args), {
    ...(opts.signal ? { signal: opts.signal } : {}),
  });
  return fromBinary(EventPageSchema, answer);
}
