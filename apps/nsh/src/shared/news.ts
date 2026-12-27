import { type Request, type Session, SessionState, TurnStatus } from "@vandra/app";

/** Something the reader should hear of, before it is put into words. */
export type News = {
  session: Session;
  what: "done" | "failed" | "interrupted" | "quiet" | "permission" | "question";
  // detail is a failure's error, or the title of what is asked for.
  detail: string;
  // tool is the agent's own name for the tool that asks for a permission.
  tool?: string;
};

// Seen is what news was decided on: each session's state, the requests
// waiting, and since when the client has watched, in the Node's milliseconds;
// requests made before then are not news.
export type Seen = {
  states: Map<string, SessionState>;
  requests: Set<string>;
  since: number;
  // quiet are the sessions whose agent was silent for long.
  quiet: Set<string>;
};

const short = (s: string, n = 120) => (s.length > n ? `${s.slice(0, n)}…` : s);

// newsOf finds what changed since seen that the reader should hear of: a turn
// that ended other than by the reader stopping it, and a request for an answer.
export function newsOf(seen: Seen, sessions: Session[], requests: Request[]): News[] {
  const out: News[] = [];
  for (const session of sessions) {
    const was = seen.states.get(session.id);
    if (was === undefined || was === SessionState.IDLE || session.state !== SessionState.IDLE)
      continue;
    const status = session.lastTurn?.status;
    if (status === TurnStatus.CANCELLED) continue;
    if (status === TurnStatus.FAILED)
      out.push({ session, what: "failed", detail: short(session.lastTurn?.error ?? "") });
    else
      out.push({
        session,
        what: status === TurnStatus.INTERRUPTED ? "interrupted" : "done",
        detail: "",
      });
  }
  for (const session of sessions) {
    if (session.quietSinceMs === 0n || seen.quiet.has(session.id) || !seen.states.has(session.id))
      continue;
    out.push({ session, what: "quiet", detail: "" });
  }
  for (const r of requests) {
    if (seen.requests.has(r.id) || r.answer || Number(r.createdMs) < seen.since) continue;
    const session = sessions.find((x) => x.id === r.sessionId);
    if (!session) continue;
    if (r.kind.case === "permission")
      out.push({
        session,
        what: "permission",
        detail: short(r.kind.value.title),
        tool: r.kind.value.tool,
      });
    else out.push({ session, what: "question", detail: "" });
  }
  return out;
}

export const seenOf = (sessions: Session[], requests: Request[], since: number): Seen => ({
  states: new Map(sessions.map((s) => [s.id, s.state])),
  requests: new Set(requests.filter((r) => !r.answer).map((r) => r.id)),
  since,
  quiet: new Set(sessions.filter((s) => s.quietSinceMs !== 0n).map((s) => s.id)),
});

// slack allows for the Node's clock being ahead of the client's.
export const slack = 5_000;
