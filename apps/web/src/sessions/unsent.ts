import type { Unsent } from "../node/keptCommands.ts";
import type { Entry } from "./model.ts";

// shownUnsent are session's unsent messages waiting on the user: kept too
// long to go without asking, or refused.
export const shownUnsent = (unsent: Unsent[], session: string) =>
  unsent.filter((u) => u.session === session && (u.stale || u.rejected !== undefined));

// pendingUnsent are session's messages on their way to its machine, shown
// in the conversation as sent until the machine takes them, in or out of
// reach.
export const pendingUnsent = (unsent: Unsent[], session: string) =>
  unsent.filter((u) => u.session === session && !u.stale && u.rejected === undefined);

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
