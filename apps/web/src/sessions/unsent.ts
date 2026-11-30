import type { QueuedMessage, SessionQueue, Turn } from "@vandra/app";
import type { Unsent } from "../node/keptCommands.ts";
import type { Entry } from "./model.ts";

// shownUnsent are session's unsent messages waiting on the user: kept too
// long to go without asking, or refused.
export const shownUnsent = (unsent: Unsent[], session: string) =>
  unsent.filter((u) => u.session === session && (u.stale || u.rejected !== undefined));

// pendingUnsent are session's messages on their way to its machine, shown
// in the conversation as sent until the machine takes them, in or out of
// reach, and then until the conversation shows them: by their sentId among
// shown.
export const pendingUnsent = (
  unsent: Unsent[],
  session: string,
  shown: ReadonlySet<string> = new Set(),
) =>
  unsent.filter(
    (u) =>
      u.session === session &&
      !u.stale &&
      u.rejected === undefined &&
      // Its answer may come after the Node shows it.
      !shown.has(u.sentId),
  );

// shownSentIds are the sentIds of the messages a session's Node shows: on
// its queue's entries, the one starting and those steering, and on its
// turns.
export function shownSentIds(queue: SessionQueue, turns: Pick<Turn, "sentId">[]): Set<string> {
  const ids = new Set<string>();
  const all = [...queue.entries, ...queue.steering, ...(queue.starting ? [queue.starting] : [])];
  for (const { sentId } of [...all, ...turns]) if (sentId) ids.add(sentId);
  return ids;
}

// unsentEntry is an unsent message as the conversation shows it.
export const unsentEntry = (u: Unsent): Entry & { kind: "message" } => ({
  kind: "message",
  id: `unsent:${u.id}`,
  role: "user",
  text: u.text,
  live: false,
  ...(u.attachments.length + u.waiting.length > 0
    ? { files: [...u.attachments, ...u.waiting].map((a) => a.name) }
    : {}),
});

// A turn and the queue entry it took can arrive in either order.
export function shownStarting(starting: QueuedMessage | undefined, turns: Pick<Turn, "sentId">[]) {
  return starting?.sentId && turns.some((t) => t.sentId === starting.sentId) ? undefined : starting;
}
