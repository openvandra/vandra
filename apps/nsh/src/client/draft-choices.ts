import type { Agent, Provider, Session } from "@vandra/app";
import { type DraftChoices, draftChoices } from "../shared/draftChoices.ts";

const order = (a: bigint, b: bigint) => (a < b ? -1 : a > b ? 1 : 0);
const sorted = new WeakMap<readonly Session[], Session[]>();
const latest = (rows: Session[]) => {
  const held = sorted.get(rows);
  if (held) return held;
  const next = rows
    .filter((session) => !session.parent)
    .sort((a, b) => order(b.createdMs, a.createdMs));
  sorted.set(rows, next);
  return next;
};

export function nativeDraftChoices(
  agents: Agent[],
  providers: Provider[],
  sessions: Session[],
  elsewhere: Session[],
  project: string | undefined,
  picked: Partial<DraftChoices>,
): DraftChoices {
  const mine = latest(sessions);
  const inProject = (session: Session) =>
    project !== undefined && (session.checkout || session.cwd) === project;
  return draftChoices(
    agents,
    providers,
    [
      ...mine.filter(inProject),
      ...mine.filter((session) => !inProject(session)),
      ...latest(elsewhere),
    ],
    picked,
    project === undefined,
  );
}
