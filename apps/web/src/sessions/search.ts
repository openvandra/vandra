import { type PastSession, type SearchHit, type Session, usageId } from "@vandra/app";
import { sessionHeading, sessionTitle } from "./projects.ts";
import type { Route } from "./route.ts";

// Found is one session a search found: the conversation to open, or the
// agent's own session to go on with, and where it mentions what was
// looked for, if in what was said rather than its title.
export interface Found {
  key: string;
  title: string;
  maskedTitle?: string;
  agent: string;
  atMs: number;
  open: { session: string } | { past: string } | null;
  hit?: SearchHit;
}

// titleHas says whether a title mentions text, whatever its case; every
// title mentions no text.
export const titleHas = (title: string, text: string) =>
  title.toLocaleLowerCase().includes(text.trim().toLocaleLowerCase());

// hitsFound is the sessions the Node found, each with what opens it.
export function hitsFound(hits: SearchHit[], sessions: Session[], history: PastSession[]): Found[] {
  const pasts = new Map(history.map((p) => [p.id, p]));
  return hits.map((h) => {
    const key = usageId(h.agent, h.native);
    const s = sessions.find((s) => s.agent === h.agent && s.native === h.native);
    const p = pasts.get(key);
    const open = s
      ? { session: s.id }
      : p?.session
        ? { session: p.session }
        : p
          ? { past: p.id }
          : null;
    const title = s ? sessionTitle(s) : p?.title || "";
    return { key, title, agent: h.agent, atMs: Number(h.atMs), open, hit: h };
  });
}

// found lists the sessions the Node found, then those whose titles alone
// mention text.
export function found(
  text: string,
  hits: SearchHit[],
  sessions: Session[],
  history: PastSession[],
): Found[] {
  const out = hitsFound(hits, sessions, history);
  const seen = new Set(out.map((f) => f.key));
  if (text.trim() === "") return out;
  for (const s of sessions) {
    const key = s.native ? usageId(s.agent, s.native) : s.id;
    if (seen.has(key) || !titleHas(sessionTitle(s), text)) continue;
    out.push({
      key,
      ...sessionHeading(s),
      agent: s.agent,
      atMs: Number(s.createdMs),
      open: { session: s.id },
    });
  }
  return out;
}

export function searchRoute(id: string, query: string, result: Found, node?: string): Route {
  return {
    kind: "conversation",
    id,
    ...(result.hit && { find: query, findItem: result.hit.item }),
    ...(node && { node }),
  };
}
