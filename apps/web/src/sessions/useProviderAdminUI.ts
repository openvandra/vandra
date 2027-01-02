import type { Remote } from "@openvandra/keywire/state";
import { getProviderAdminUI, type ProviderAdminUI } from "@vandra/app";
import { useEffect, useState } from "react";

const CACHE_TTL_MS = 15_000;

type CachedAdminUI = {
  promise: Promise<ProviderAdminUI>;
  checkedAt: number;
  consumedInitialEntry: boolean;
};

const asked = new WeakMap<object, CachedAdminUI>();

export type ProviderAdminUIInfo = {
  available: boolean;
  pluginId: string;
  basePath: string;
  claimEntryPath: () => Promise<string>;
};

const UNAVAILABLE: ProviderAdminUIInfo = {
  available: false,
  pluginId: "",
  basePath: "",
  claimEntryPath: async () => "",
};

function basePathOf(entryPath: string): string {
  const idx = entryPath.indexOf("_enter");
  return idx >= 0 ? entryPath.slice(0, idx) : entryPath;
}

// useProviderAdminUI asks whether the Node's active provider plugin exposes
// a native configuration UI. Only valid when client is the entry Node whose
// HTTP server serves the current origin.
export function useProviderAdminUI(
  client: Pick<Remote, "query"> | undefined,
): ProviderAdminUIInfo | undefined {
  const [info, setInfo] = useState<ProviderAdminUIInfo>();
  useEffect(() => {
    if (!client) {
      setInfo(undefined);
      return;
    }
    const now = Date.now();
    let held = asked.get(client);
    if (!held || now - held.checkedAt > CACHE_TTL_MS) {
      held = {
        promise: getProviderAdminUI(client),
        checkedAt: now,
        consumedInitialEntry: false,
      };
      asked.set(client, held);
    }
    const entry = held;
    let live = true;
    entry.promise.then(
      (res) => {
        if (!live) return;
        if (!res.available || !res.entryPath) {
          setInfo(UNAVAILABLE);
          return;
        }
        const initialEntryPath = res.entryPath;
        setInfo({
          available: true,
          pluginId: res.pluginId,
          basePath: basePathOf(initialEntryPath),
          claimEntryPath: async () => {
            if (!entry.consumedInitialEntry) {
              entry.consumedInitialEntry = true;
              return initialEntryPath;
            }
            const fresh = await getProviderAdminUI(client);
            return fresh.available ? fresh.entryPath : "";
          },
        });
      },
      () => {
        if (asked.get(client) === entry) asked.delete(client);
        if (live) setInfo(UNAVAILABLE);
      },
    );
    return () => {
      live = false;
    };
  }, [client]);
  return info;
}
