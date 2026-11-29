import type { Remote } from "@bowl42/keywire/state";
import { useEffect, useState } from "react";
import { askWorktrees, knownWorktrees, type Worktrees } from "./worktreeCache.ts";

// useBranches asks a Node which branch each project's own checkout is on,
// showing what it last said meanwhile. A path missing from the result is
// still loading, not a git repository, or failed: the page shows the same
// mark for all three.
export function useBranches(client: Remote | undefined, paths: string[]) {
  const key = paths.join("\n");
  const [, setAnswered] = useState(0);
  useEffect(() => {
    if (!client || !key) return;
    let active = true;
    void Promise.allSettled(key.split("\n").map((path) => askWorktrees(client, path))).then(
      () => active && setAnswered((n) => n + 1),
    );
    return () => {
      active = false;
    };
  }, [client, key]);
  if (!client) return undefined;
  return ownBranches(
    paths,
    paths.map((path) => knownWorktrees(client, path)),
  );
}

// ownBranches keeps the branch of each path's own checkout, leaving out
// paths not known, that are not repositories, or that are detached.
export function ownBranches(paths: string[], known: (Worktrees | undefined)[]) {
  const branches = new Map<string, string>();
  known.forEach((worktrees, i) => {
    const own = worktrees?.checkouts.find((c) => c.path === paths[i]);
    if (own?.branch) branches.set(paths[i]!, own.branch);
  });
  return branches;
}
