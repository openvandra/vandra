import type { Remote } from "@openvandra/keywire/state";
import { decodeQueue, queueCollection, translationsCollection } from "@vandra/app";
import { useMemo } from "react";
import { useCollection } from "../node/hooks.ts";

// useSessionQueue mirrors a session's queue and its entry about to start;
// with keep, its Node's key, it is kept as useCollection keeps it.
export function useSessionQueue(client: Remote, session: string, keep?: string) {
  const rows = useCollection(client, queueCollection(session), keep);
  const copies = useCollection(client, translationsCollection(session), keep);
  return useMemo(() => decodeQueue(rows ?? [], copies ?? []), [rows, copies]);
}
