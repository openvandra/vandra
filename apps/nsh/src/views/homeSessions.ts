import type { Request, Session } from "@vandra/app";
import { awaited, conversationStatus } from "./conversationStatus.ts";

// Home lists attention across projects, followed by idle scratch conversations.
// Project conversations remain available on their project's page, as on web.
export function homeSessions(
  sessions: readonly Session[],
  requests: readonly Request[],
  query: string,
) {
  const text = query.trim().toLowerCase();
  const waiting = awaited(requests);
  return sessions.filter(
    (session) =>
      !session.unlisted &&
      (!!conversationStatus(session, waiting) || session.scratch || session.home) &&
      (session.title || "Untitled").toLowerCase().includes(text),
  );
}

// Keep ongoing rows under the same finger as their activity times change.
// New rows take their ranked slots, removed rows disappear immediately.
export function keepOrder(before: readonly string[], ranked: readonly string[]): readonly string[] {
  if (!before.length || !ranked.length) return ranked;
  const next = new Set(ranked);
  const staying = before.filter((id) => next.has(id));
  if (staying.length === before.length && before.length === ranked.length) return before;
  const known = new Set(staying);
  let i = 0;
  return ranked.map((id) => (known.has(id) ? staying[i++]! : id));
}
