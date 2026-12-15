import { decodeUpdate, UPDATE, type Update, UpdateState } from "@vandra/app";
import { useEffect, useSyncExternalStore } from "react";
import { useCollection } from "../node/hooks.ts";
import type { NodeClient } from "../node/nodes.ts";

// installing says a Node is on its way to a release it was asked for.
export const installing = (u: Update) =>
  u.state === UpdateState.DOWNLOADING || u.state === UpdateState.READY;

// known is what each Node last told of its update, by key, outside any
// component: the rail may be built again, and starting from nothing would
// hide the list until every Node tells again.
const known = (() => {
  let all: Record<string, Update> = {};
  const listeners = new Set<() => void>();
  return {
    get: () => all,
    set: (key: string, update: Update) => {
      all = { ...all, [key]: update };
      for (const l of listeners) l();
    },
    subscribe: (l: () => void) => {
      listeners.add(l);
      return () => listeners.delete(l);
    },
  };
})();

// useNodeUpdates is what each Node last told of its update, by key.
export function useNodeUpdates(): Record<string, Update> {
  return useSyncExternalStore(known.subscribe, known.get);
}

// UpdateWatches mirror each Node's update into known while mounted.
export function UpdateWatches({ nodes }: { nodes: NodeClient[] }) {
  return nodes.map((n) => <UpdateWatch key={n.entry.key} node={n} />);
}

function UpdateWatch({ node }: { node: NodeClient }) {
  const rows = useCollection(node.client, UPDATE);
  const data = rows?.find((r) => r.id === UPDATE)?.data;
  const key = node.entry.key;
  useEffect(() => {
    if (!data) return;
    known.set(key, decodeUpdate(data));
  }, [key, data]);
  return null;
}
