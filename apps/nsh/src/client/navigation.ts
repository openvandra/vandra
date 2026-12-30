import { type Project, type Request, type Session, SessionState, TurnStatus } from "@vandra/app";

// latest orders conversations as the web client does: by when each last
// stopped, or started if it never has, so one moves up as a turn ends and
// not while it runs.
export const latest = (s: Session) => Math.max(Number(s.stoppedMs), Number(s.createdMs));

// Use the wire id, independent of the mirror's insertion order or locale.
export const compareId = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);
export const compareSessions = (a: Session, b: Session) =>
  latest(b) - latest(a) || compareId(a.id, b.id);

type NavRow = {
  id: string;
  drawnIcon: true;
  agent: string;
  title: string;
  status: "waiting" | "running" | "error" | "unread" | undefined;
  stoppedMs: number;
  keepVisible: boolean;
};

// Reuse immutable row objects across incremental session updates:
// when 1 session out of 3,700 changes, only that session rebuilds its row.
const rowCache = new WeakMap<Session, { waiting: boolean; row: NavRow }>();

export function sessionRow(s: Session, isWaiting: boolean): NavRow {
  const cached = rowCache.get(s);
  if (cached && cached.waiting === isWaiting) return cached.row;
  const status =
    isWaiting || s.watches.some((w) => w.attention)
      ? ("waiting" as const)
      : s.state === SessionState.RUNNING ||
          s.state === SessionState.CANCELLING ||
          s.elsewhere?.busy ||
          s.retry ||
          s.background.length > 0 ||
          s.watches.some((w) => w.hold)
        ? ("running" as const)
        : s.lastTurn?.status === TurnStatus.FAILED
          ? ("error" as const)
          : undefined;
  const row: NavRow = {
    id: s.id,
    drawnIcon: true as const,
    agent: s.agent,
    title: s.title || "Untitled conversation",
    status,
    stoppedMs: Number(s.stoppedMs),
    // Only compact children that have actually stopped.
    keepVisible: s.stoppedMs === 0n,
  };
  rowCache.set(s, { waiting: isWaiting, row });
  return row;
}

export function navigation(
  sessions: readonly Session[],
  saved: readonly Project[],
  requests: readonly Request[] = [],
) {
  const listed = sessions.filter((s) => !s.unlisted).sort(compareSessions);
  const waiting = new Set(requests.filter((r) => !r.answer).map((r) => r.sessionId));
  const row = (s: Session) => sessionRow(s, waiting.has(s.id));
  const removedAt = new Map(saved.filter((p) => p.hidden).map((p) => [p.path, p.addedMs]));
  const projectSessions = listed.filter((session) => {
    const at = removedAt.get(session.checkout || session.cwd);
    if (at === undefined || session.activeMs > at || session.createdMs > at) return true;
    const status = row(session).status;
    return status === "running" || status === "waiting";
  });
  const shown = new Map(saved.filter((p) => !p.hidden).map((p) => [p.path, p]));
  const paths = new Set(shown.keys());
  const byPath = new Map<string, Session[]>();
  for (const s of projectSessions) {
    if (s.scratch || s.home) continue;
    const path = s.checkout || s.cwd;
    if (s.cwd) paths.add(path);
    const held = byPath.get(path);
    if (held) held.push(s);
    else byPath.set(path, [s]);
  }
  const projects = [...paths].sort(compareId).map((path) => {
    const own = byPath.get(path) ?? [];
    return {
      id: path,
      path,
      active: own.reduce(
        (at, s) => Math.max(Number(s.createdMs), at),
        Number(shown.get(path)?.addedMs ?? 0n),
      ),
      conversations: own.map(row),
    };
  });
  return { projects, loose: listed.filter((s) => s.scratch || s.home || !s.cwd).map(row) };
}
