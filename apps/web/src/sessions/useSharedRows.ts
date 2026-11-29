import { useEffect, useState, useSyncExternalStore } from "react";
import type { NodeClient } from "../node/nodes.ts";
import type { GuestConnections } from "./guestConnection.ts";
import { type SharedRow, SharedRows } from "./sharedRows.ts";

const empty: SharedRow[] = [];
const noop = () => () => {};
export function useSharedCatalog(nodes: NodeClient[], guests: GuestConnections) {
  const [store, setStore] = useState<SharedRows>();
  useEffect(() => {
    const next = new SharedRows(guests);
    setStore(next);
    return () => next.close();
  }, [guests]);
  useEffect(() => {
    store?.update(nodes);
  }, [nodes, store]);
  const rows = useSyncExternalStore(store?.subscribe ?? noop, store?.snapshot ?? (() => empty));
  return { rows, synced: store?.synced ?? false };
}
