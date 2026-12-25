import type { Remote } from "@openvandra/keywire/state";
import { useEffect, useState, useSyncExternalStore } from "react";
import { type GuestTranscript, GuestTranscriptStore } from "./guestTranscript.ts";

const empty: GuestTranscript = { entries: [], base: 0n, epoch: new Uint8Array() };
const noop = () => () => {};
export function useGuestTranscript(client: Remote, name: string) {
  const [store, setStore] = useState<GuestTranscriptStore>();
  const [loading, setLoading] = useState(false);
  useEffect(() => {
    const next = new GuestTranscriptStore(client, name);
    setStore(next);
    return () => next.close();
  }, [client, name]);
  const view = useSyncExternalStore(store?.subscribe ?? noop, store?.snapshot ?? (() => empty));
  return {
    ...view,
    loading,
    loadEarlier: () => {
      if (!store) return;
      setLoading(true);
      void store
        .earlier()
        .catch(() => {})
        .finally(() => setLoading(false));
    },
  };
}
