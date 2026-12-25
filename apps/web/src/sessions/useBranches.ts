import type { Remote } from "@openvandra/keywire/state";
import { useEffect, useState } from "react";
import { askBranch, knownBranch } from "./branchCache.ts";

// useBranches asks a Node which branch each project's own checkout is on,
// showing what it last said meanwhile. A path missing from the result is
// still loading, not a checkout, detached, or failed: the page shows the
// same mark for all four.
export function useBranches(client: Remote | undefined, paths: string[]) {
  const key = paths.join("\n");
  const [, setAnswered] = useState(0);
  useEffect(() => {
    if (!client || !key) return;
    let active = true;
    for (const path of key.split("\n"))
      askBranch(client, path).then(
        () => active && setAnswered((n) => n + 1),
        () => {},
      );
    return () => {
      active = false;
    };
  }, [client, key]);
  if (!client) return undefined;
  const branches = new Map<string, string>();
  for (const path of paths) {
    const name = knownBranch(client, path);
    if (name) branches.set(path, name);
  }
  return branches;
}
