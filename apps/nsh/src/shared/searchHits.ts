import type { PastSession, SearchHit, Session } from "@vandra/app";
import { usageId } from "@vandra/app";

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

// hitsFound is the sessions the Node found, each with what opens it and
// its title as title names a session.
export function hitsFound(
  hits: SearchHit[],
  sessions: Session[],
  history: PastSession[],
  title: (s: Session) => string,
): Found[] {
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
    return {
      key,
      title: s ? title(s) : p?.title || "",
      agent: h.agent,
      atMs: Number(h.atMs),
      open,
      hit: h,
    };
  });
}

// found lists the sessions the Node found, then those whose titles alone
// mention text.
export function found(
  text: string,
  hits: SearchHit[],
  sessions: Session[],
  history: PastSession[],
  heading: (s: Session) => { title: string; maskedTitle?: string },
): Found[] {
  const title = (s: Session) => heading(s).title;
  const out = hitsFound(hits, sessions, history, title);
  const seen = new Set(out.map((f) => f.key));
  if (text.trim() === "") return out;
  for (const s of sessions) {
    const key = s.native ? usageId(s.agent, s.native) : s.id;
    if (seen.has(key) || !titleHas(title(s), text)) continue;
    out.push({
      key,
      ...heading(s),
      agent: s.agent,
      atMs: Number(s.createdMs),
      open: { session: s.id },
    });
  }
  return out;
}
