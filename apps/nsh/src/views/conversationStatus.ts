import { type Request, type Session, SessionState, TurnStatus } from "@vandra/app";
import type { ConversationStatusMarkStatus as ConversationStatus } from "agentui/native";

/** The conversations that wait for an answer. */
export const awaited = (requests: readonly Request[]): ReadonlySet<string> =>
  new Set(requests.filter((request) => !request.answer).map((request) => request.sessionId));

export function conversationStatus(
  session: Session,
  waiting: ReadonlySet<string>,
): ConversationStatus | undefined {
  if (waiting.has(session.id)) return "waiting";
  if (
    session.state === SessionState.RUNNING ||
    session.state === SessionState.CANCELLING ||
    session.elsewhere?.busy
  )
    return "running";
  if (session.lastTurn?.status === TurnStatus.FAILED) return "error";
  return undefined;
}
