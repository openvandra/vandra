import type { QueuedMessage, SentMessage, Turn } from "@vandra/app";
import type { Unsent } from "../node/keptCommands.ts";
import type { Entry } from "./model.ts";

// shownUnsent are session's unsent messages waiting on the user: kept too
// long to go without asking, or refused.
export const shownUnsent = (unsent: Unsent[], session: string) =>
  unsent.filter((u) => u.session === session && (u.stale || u.rejected !== undefined));

// pendingUnsent are session's messages shown as sending until the Node
// supplies their durable outcomes, whether this device is connected or not.
export const pendingUnsent = (
  unsent: Unsent[],
  session: string,
  settled: ReadonlySet<string> = new Set(),
) =>
  unsent.filter(
    (u) =>
      u.session === session &&
      !u.stale &&
      u.rejected === undefined &&
      // Its command answer may come after the authoritative outcome.
      !settled.has(u.sentId),
  );

// Only the Node's durable outcomes settle a retained copy. Transient queue
// entries and turns can come and go while this conversation is unmounted.
export const settledSentIds = (sent: readonly SentMessage[], sender: string): Set<string> =>
  new Set(sent.filter((m) => m.sender === sender).map((m) => m.sentId));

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
export function shownStarting(
  starting: QueuedMessage | undefined,
  turns: Pick<Turn, "sentId" | "sender">[],
) {
  return starting?.sentId &&
    turns.some((t) => t.sentId === starting.sentId && t.sender === starting.sender)
    ? undefined
    : starting;
}
