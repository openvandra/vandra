import type { Remote } from "@openvandra/keywire/state";
import type { Checkout } from "@vandra/app";
import { useEffect, useState } from "react";
import { t } from "../shared/messages.ts";
import { askWorktrees, knownWorktrees } from "./worktreeCache.ts";

// useWorktrees asks a Node for a project's checkouts, showing what it last
// said meanwhile.
export function useWorktrees(client: Remote, project: string | null) {
  const [result, setResult] = useState<{
    client: Remote;
    revision: number;
    project: string;
    checkouts: Checkout[];
    branches: string[];
    main: string;
    error: string;
    partial: boolean;
  }>();
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    let active = true;
    if (project) {
      setResult(undefined);
      void askWorktrees(client, project).then(
        ({ checkouts, branches, main, partial }) => {
          if (active)
            setResult({
              client,
              revision: retry,
              project,
              checkouts: checkouts.filter((c) => !c.gone),
              branches,
              main,
              partial,
              error: "",
            });
        },
        (error: unknown) => {
          if (active)
            setResult({
              client,
              revision: retry,
              project,
              checkouts: [],
              branches: [],
              main: "",
              partial: false,
              error: t("draft.checkoutsFailed", {
                error: error instanceof Error ? error.message : String(error),
              }),
            });
        },
      );
    }
    return () => {
      active = false;
    };
  }, [client, project, retry]);
  const asked =
    result?.client === client && result.project === project && result.revision === retry
      ? result
      : undefined;
  const known = project === null ? undefined : knownWorktrees(client, project);
  const current =
    asked ??
    (known && {
      checkouts: known.checkouts.filter((c) => !c.gone),
      branches: known.branches,
      main: known.main,
      partial: known.partial,
      error: "",
    });
  return {
    checkouts: current?.checkouts ?? [],
    // branches are those no checkout holds; main, where new work starts.
    branches: current?.branches ?? [],
    main: current?.main ?? "",
    error: current?.error ?? "",
    partial: current?.partial ?? false,
    loading: project !== null && current === undefined,
    retry: () => setRetry((n) => n + 1),
  };
}
