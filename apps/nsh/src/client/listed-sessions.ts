import type { Session } from "@vandra/app";

// What the sidebar goes by. When a conversation was last active is not of it,
// but for one of a project that was taken off, which its going on brings back.
const same = (a: Session, b: Session) =>
  a.id === b.id &&
  a.title === b.title &&
  a.agent === b.agent &&
  a.state === b.state &&
  a.unlisted === b.unlisted &&
  a.stoppedMs === b.stoppedMs &&
  a.createdMs === b.createdMs &&
  a.cwd === b.cwd &&
  a.checkout === b.checkout &&
  a.scratch === b.scratch &&
  a.home === b.home &&
  a.parent === b.parent &&
  a.elsewhere?.busy === b.elsewhere?.busy &&
  Boolean(a.retry) === Boolean(b.retry) &&
  a.background.length === b.background.length &&
  a.watches.some((w) => w.attention) === b.watches.some((w) => w.attention) &&
  a.watches.some((w) => w.hold) === b.watches.some((w) => w.hold) &&
  a.lastTurn?.status === b.lastTurn?.status;

/**
 * next, or previous where the sidebar would show the same: an agent at work
 * moves its conversation's activity many times a minute.
 */
export function listedSessions(
  previous: Session[] | undefined,
  next: Session[],
  removed: ReadonlySet<string>,
): Session[] {
  if (previous?.length !== next.length) return next;
  for (let index = 0; index < next.length; index++) {
    const a = previous[index]!;
    const b = next[index]!;
    if (a === b) continue;
    if (!same(a, b)) return next;
    if (a.activeMs !== b.activeMs && removed.has(b.checkout || b.cwd)) return next;
  }
  return previous;
}
