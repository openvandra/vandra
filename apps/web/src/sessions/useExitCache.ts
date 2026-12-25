import { fromBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { EXITS, ExitSchema } from "@vandra/app";
import { useCollections } from "../node/hooks.ts";
import { byExit, type ExitCache } from "./cacheRate.ts";
import { useExitStatuses } from "./useExitStatuses.ts";

// useExitCache is the cache rewrite of each Exit the clients' Nodes
// borrowed from in the last 24 hours.
export function useExitCache(clients: Remote[]): ExitCache[] {
  const statuses = useExitStatuses(clients);
  const rows = useCollections(clients, EXITS);
  const names = new Map<string, string>();
  for (const r of rows.flat()) {
    if (!r || r.deleted) continue;
    const e = fromBinary(ExitSchema, r.data);
    if (e.host?.name) names.set(e.id, e.host.name);
  }
  return byExit(
    statuses.flatMap((s) => s ?? []),
    (id) => names.get(id) ?? id,
    Date.now(),
  );
}
