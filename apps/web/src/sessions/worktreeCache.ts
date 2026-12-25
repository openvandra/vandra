import type { Remote } from "@openvandra/keywire/state";
import { listWorktrees } from "@vandra/app";

export type Worktrees = Awaited<ReturnType<typeof listWorktrees>>;

// What each Node last said of each path's checkouts, so that a page shows
// it at once while asking anew. A failed ask keeps what was known.
const known = new WeakMap<Remote, Map<string, Worktrees>>();

// knownPaths bounds how many paths are kept for each Node, the least
// recently asked forgotten first.
export const knownPaths = 512;

export function knownWorktrees(client: Remote, path: string): Worktrees | undefined {
  return known.get(client)?.get(path);
}

// askWorktrees asks client for path's checkouts and keeps the answer.
export async function askWorktrees(client: Remote, path: string): Promise<Worktrees> {
  const answer = await listWorktrees(client, path);
  const paths = known.get(client) ?? new Map<string, Worktrees>();
  known.set(client, paths);
  paths.delete(path);
  paths.set(path, answer);
  if (paths.size > knownPaths) paths.delete(paths.keys().next().value!);
  return answer;
}
