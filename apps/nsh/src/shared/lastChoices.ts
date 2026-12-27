import { projectDir } from "./projectDir.ts";

// A conversation's choices, as the Node keeps them.
export type Used = {
  agent: string;
  provider: string;
  model: string;
  effort: string;
  permission: string;
};

type Started = Used & {
  cwd: string;
  checkout: string;
  createdMs: bigint;
  parent: string;
};

// lastChoices is what the conversations started here chose, the latest
// first: those in project before the rest, then those on the Network's
// other machines (elsewhere), for a machine with none yet. A new one
// starts as they did, so every device starts alike. Agents' own
// conversations are left out.
export function lastChoices(
  sessions: readonly Started[],
  project: string | null,
  elsewhere: readonly Started[] = [],
): Used[] {
  const latest = (list: readonly Started[]) =>
    list.filter((s) => !s.parent).sort((a, b) => Number(b.createdMs - a.createdMs));
  const mine = latest(sessions);
  const inProject = (s: Started) => project !== null && projectDir(s) === project;
  return [...mine.filter(inProject), ...mine.filter((s) => !inProject(s)), ...latest(elsewhere)];
}

// inNewWorktree says whether the project's latest conversation ran in a
// checkout of its own rather than the project's: so a new one starts in a
// new worktree. Agents' own conversations are left out.
export function inNewWorktree(sessions: readonly Started[], project: string | null): boolean {
  const latest = sessions
    .filter((s) => !s.parent && project !== null && projectDir(s) === project)
    .reduce<Started | undefined>((a, s) => (!a || s.createdMs > a.createdMs ? s : a), undefined);
  if (!latest?.checkout) return false;
  const sep = latest.checkout.includes("\\") ? "\\" : "/";
  return latest.cwd !== latest.checkout && !latest.cwd.startsWith(latest.checkout + sep);
}
