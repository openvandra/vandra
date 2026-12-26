import type { Remote } from "@openvandra/keywire/state";
import { listProviderCatalog, type ProviderCatalog } from "@vandra/app";
import { useEffect, useState } from "react";

// asked keeps, per Node, the catalog last asked of it, for the dialects
// it was asked for: the sidebar and the page ask alike.
const asked = new WeakMap<object, { key: string; catalog: Promise<ProviderCatalog> }>();

// useProviderCatalog is the Node's model catalog, as it lists the
// providers serving dialects; undefined until it answers, or if it fails.
export function useProviderCatalog(
  client: Pick<Remote, "query">,
  dialects: string[],
): ProviderCatalog | undefined {
  const key = dialects.toSorted().join(" ");
  const [catalog, setCatalog] = useState<ProviderCatalog>();
  useEffect(() => {
    let held = asked.get(client);
    if (held?.key !== key) {
      held = { key, catalog: listProviderCatalog(client, key ? key.split(" ") : []) };
      asked.set(client, held);
    }
    let live = true;
    held.catalog.then(
      (c) => live && setCatalog(c),
      () => {
        // Asked again next time, rather than kept failing.
        if (asked.get(client) === held) asked.delete(client);
      },
    );
    return () => {
      live = false;
    };
  }, [client, key]);
  return catalog;
}
