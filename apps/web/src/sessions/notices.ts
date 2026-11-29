import { type Request, type Session, SessionState, TurnStatus } from "@vandra/app";
import { useEffect, useRef } from "react";
import { t } from "../shared/messages.ts";
import { notify } from "../shared/shell.ts";
import { sessionTitle } from "./projects.ts";
import { routeHref } from "./route.ts";

export type Notice = { session: string; title: string; body: string };

// Seen is what notices were decided on: each session's state, the
// requests waiting, and since when the client has watched, in the Node's
// milliseconds; requests made before then are not news.
export type Seen = {
  states: Map<string, SessionState>;
  requests: Set<string>;
  since: number;
  // quiet are the sessions whose agent was silent for long.
  quiet: Set<string>;
};

const short = (s: string, n = 120) => (s.length > n ? `${s.slice(0, n)}…` : s);

// notices finds what changed since seen that the reader should hear of: a
// turn that ended other than by the reader stopping it, and a request for
// an answer.
export function notices(seen: Seen, sessions: Session[], requests: Request[]): Notice[] {
  const out: Notice[] = [];
  for (const s of sessions) {
    const was = seen.states.get(s.id);
    if (was === undefined || was === SessionState.IDLE || s.state !== SessionState.IDLE) continue;
    const status = s.lastTurn?.status;
    if (status === TurnStatus.CANCELLED) continue;
    const body =
      status === TurnStatus.FAILED
        ? t("notice.failed", { error: short(s.lastTurn?.error ?? "") })
        : status === TurnStatus.INTERRUPTED
          ? t("notice.interrupted")
          : t("notice.done");
    out.push({ session: s.id, title: sessionTitle(s), body });
  }
  for (const s of sessions) {
    if (s.quietSinceMs === 0n || seen.quiet.has(s.id) || !seen.states.has(s.id)) continue;
    out.push({ session: s.id, title: sessionTitle(s), body: t("notice.quiet") });
  }
  for (const r of requests) {
    if (seen.requests.has(r.id) || r.answer || Number(r.createdMs) < seen.since) continue;
    const s = sessions.find((x) => x.id === r.sessionId);
    if (!s) continue;
    const body =
      r.kind.case === "permission"
        ? t("notice.permission", { title: short(r.kind.value.title) })
        : t("notice.question");
    out.push({ session: s.id, title: sessionTitle(s), body });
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
const slack = 5_000;

// useNotices tells the reader of what notices finds, unless they are
// looking at that conversation. A session first seen, as when the client
// first has it, says nothing until it changes.
export function useNotices(
  sessions: Session[],
  requests: Request[],
  viewing: string | undefined,
  node?: string,
) {
  const since = useRef(Date.now() + slack);
  const seen = useRef<Seen | undefined>(undefined);
  const viewingRef = useRef(viewing);
  viewingRef.current = viewing;
  useEffect(() => {
    const prev = seen.current ?? seenOf([], [], since.current);
    seen.current = seenOf(sessions, requests, since.current);
    const looking = document.visibilityState === "visible" && document.hasFocus();
    for (const n of notices(prev, sessions, requests)) {
      if (looking && viewingRef.current === n.session) continue;
      notify(
        n.title,
        n.body,
        routeHref({ kind: "conversation", id: n.session, ...(node ? { node } : {}) }),
      );
    }
  }, [sessions, requests, node]);
}
