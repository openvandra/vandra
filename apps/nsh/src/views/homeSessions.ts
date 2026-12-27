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
