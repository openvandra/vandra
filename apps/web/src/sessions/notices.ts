import type { Remote } from "@openvandra/keywire/state";
import { type Event, followEvents, RequestKind, type Session, TurnEnd } from "@vandra/app";
import { useEffect, useRef } from "react";
import { pageDiagnostics } from "../shared/diagnostics.ts";
import { t } from "../shared/messages.ts";
import { notify } from "../shared/shell.ts";
import { sessionTitle } from "./projects.ts";
import { routeHref } from "./route.ts";

export type Notice = { session: string; title: string; body: string };

const short = (s: string, n = 120) => (s.length > n ? `${s.slice(0, n)}…` : s);

// noticeOf is what the reader should hear of e, if anything: a turn that
// ended, unless the reader stopped it or another follows at once, and a
// request for an answer. sessions name the session it is of. links says
// whether the reader may answer a link an agent offers: a device paired
// for a while may not, and hears nothing of one.
export function noticeOf(e: Event, sessions: Session[], links = true): Notice | undefined {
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
      if (r.autoApproved) return undefined;
      return notice(
        r.kind === RequestKind.PERMISSION
          ? t("notice.permission", { title: short(r.title) })
          : r.kind === RequestKind.SECRET
            ? t("notice.secret", { label: short(r.title) })
            : t("notice.question"),
      );
    }
    // A link the agent offers without waiting; what it says stays out of
    // the event.
    case "promptOpened":
      return links && e.payload.value.kind === "link" ? notice(t("notice.link")) : undefined;
    case "watchAttention":
      return notice(t("watch.attention", { attention: short(e.payload.value.attention) }));
    case "sessionStatus": {
      const st = e.payload.value;
      if (st.quiet && st.changed.includes("quiet")) return notice(t("notice.quiet"));
      return undefined;
    }
  }
  return undefined;
}

// useNotices tells the reader of what happens on a Node, as its events
// say, unless they are looking at that conversation. What happened
// before it started watching is not news.
export function useNotices(
  client: Pick<Remote, "feed" | "remove">,
  sessions: Session[],
  viewing: string | undefined,
  node: string,
  primary: boolean,
  links: boolean,
) {
  const sessionsRef = useRef(sessions);
  sessionsRef.current = sessions;
  const viewingRef = useRef(viewing);
  viewingRef.current = viewing;
  const tell = (n: Notice) => {
    const looking = document.visibilityState === "visible" && document.hasFocus();
    if (looking && viewingRef.current === n.session) return;
    notify(
      n.title,
      n.body,
      routeHref({ kind: "conversation", id: n.session, ...(primary ? {} : { node }) }),
    );
  };
  const linksRef = useRef(links);
  linksRef.current = links;
  const tellRef = useRef(tell);
  tellRef.current = tell;
  useEffect(
    () =>
      followEvents(client, (e) => {
        pageDiagnostics.nodeEvent(viewingRef.current, e, node);
        const n = noticeOf(e, sessionsRef.current, linksRef.current);
        if (n) tellRef.current(n);
      }),
    [client, node],
  );
}
