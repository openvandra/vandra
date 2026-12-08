import type { Remote } from "@bowl42/keywire/state";
import {
  type Event,
  type EventCursor,
  RequestKind,
  type Session,
  TurnEnd,
  watchEvents,
} from "@vandra/app";
import { useEffect, useRef } from "react";
import { t } from "../shared/messages.ts";
import { notify } from "../shared/shell.ts";
import { sessionTitle } from "./projects.ts";
import { routeHref } from "./route.ts";

export type Notice = { session: string; title: string; body: string };

const short = (s: string, n = 120) => (s.length > n ? `${s.slice(0, n)}…` : s);

// noticeTypes are the events notices come from.
export const noticeTypes = ["turn.ended", "request.opened"];

// noticeOf is what the reader should hear of e, if anything: a turn that
// ended, unless the reader stopped it or another follows at once, and a
// request for an answer. sessions name the session it is of.
export function noticeOf(e: Event, sessions: Session[]): Notice | undefined {
  const s = sessions.find((x) => x.id === e.session);
  if (!s) return undefined;
  const notice = (body: string) => ({ session: s.id, title: sessionTitle(s), body });
  switch (e.payload.case) {
    case "turnEnded": {
      const end = e.payload.value;
      if (end.continues || end.outcome === TurnEnd.CANCELLED) return undefined;
      if (end.outcome === TurnEnd.FAILED || end.outcome === TurnEnd.LIMIT_REACHED) {
        return notice(t("notice.failed", { error: short(end.error) }));
      }
      if (end.outcome === TurnEnd.INTERRUPTED) return notice(t("notice.interrupted"));
      return notice(t("notice.done"));
    }
    case "requestOpened": {
      const r = e.payload.value;
      return notice(
        r.kind === RequestKind.PERMISSION
          ? t("notice.permission", { title: short(r.title) })
          : t("notice.question"),
      );
    }
  }
  return undefined;
}

// Seen is what quiet notices were decided on: the sessions known, and
// those whose agent was then silent for long.
export type Seen = { known: Set<string>; quiet: Set<string> };

export const seenOf = (sessions: Session[]): Seen => ({
  known: new Set(sessions.map((s) => s.id)),
  quiet: new Set(sessions.filter((s) => s.quietSinceMs !== 0n).map((s) => s.id)),
});

// quietNotices are the sessions whose agent went silent for long since
// seen; a session first seen says nothing. Silence is state, not an
// event: it is told as the sessions change.
export function quietNotices(seen: Seen, sessions: Session[]): Notice[] {
  return sessions
    .filter((s) => s.quietSinceMs !== 0n && seen.known.has(s.id) && !seen.quiet.has(s.id))
    .map((s) => ({ session: s.id, title: sessionTitle(s), body: t("notice.quiet") }));
}

// retryMs is how long a watch that failed waits to be made again.
const retryMs = 2_000;

// useNotices tells the reader of what happens on a Node, as its events
// say, unless they are looking at that conversation. What happened
// before it started watching is not news.
export function useNotices(
  client: Pick<Remote, "query">,
  sessions: Session[],
  viewing: string | undefined,
  node?: string,
) {
  const sessionsRef = useRef(sessions);
  sessionsRef.current = sessions;
  const viewingRef = useRef(viewing);
  viewingRef.current = viewing;
  const seen = useRef<Seen>(seenOf([]));
  const tell = (n: Notice) => {
    const looking = document.visibilityState === "visible" && document.hasFocus();
    if (looking && viewingRef.current === n.session) return;
    notify(
      n.title,
      n.body,
      routeHref({ kind: "conversation", id: n.session, ...(node ? { node } : {}) }),
    );
  };
  const tellRef = useRef(tell);
  tellRef.current = tell;
  useEffect(() => {
    const stop = new AbortController();
    void (async () => {
      let cursor: EventCursor | undefined;
      while (!stop.signal.aborted) {
        try {
          const page = await watchEvents(
            client,
            cursor,
            { types: noticeTypes },
            { signal: stop.signal },
          );
          cursor = page.next;
          for (const e of page.events) {
            const n = noticeOf(e, sessionsRef.current);
            if (n) tellRef.current(n);
          }
        } catch {
          await new Promise((done) => setTimeout(done, retryMs));
        }
      }
    })();
    return () => stop.abort();
  }, [client]);
  useEffect(() => {
    const was = seen.current;
    seen.current = seenOf(sessions);
    for (const n of quietNotices(was, sessions)) tellRef.current(n);
  }, [sessions]);
}
