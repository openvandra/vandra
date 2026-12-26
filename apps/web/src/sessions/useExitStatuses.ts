import type { Remote } from "@openvandra/keywire/state";
import { type ExitStatus, exitStatuses } from "@vandra/app";
import { useEffect, useState } from "react";

// useExitStatuses is how each client's Node last reached the Exits it
// borrows, each asked again 15 seconds after it answers, or a second
// after it fails, as while it is still being connected to; undefined for
// one that has not answered.
export function useExitStatuses(clients: Remote[]): (ExitStatus[] | undefined)[] {
  const [rows, setRows] = useState<(ExitStatus[] | undefined)[]>([]);
  // biome-ignore lint/correctness/useExhaustiveDependencies: The clients themselves, not the array holding them.
  useEffect(() => {
    let active = true;
    const timers: ReturnType<typeof setTimeout>[] = [];
    setRows(clients.map(() => undefined));
    clients.forEach((client, i) => {
      const refresh = async () => {
        const answer = await exitStatuses(client).catch(() => undefined);
        if (!active) return;
        if (answer) setRows((all) => all.map((r, j) => (j === i ? answer : r)));
        timers[i] = setTimeout(() => void refresh(), answer ? 15_000 : 1_000);
      };
      void refresh();
    });
    return () => {
      active = false;
      for (const timer of timers) clearTimeout(timer);
    };
  }, [...clients]);
  return rows;
}
