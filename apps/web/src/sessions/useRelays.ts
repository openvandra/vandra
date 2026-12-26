import type { Remote } from "@openvandra/keywire/state";
import {
  type CloudflareConnect,
  CloudflareState,
  cancelCloudflare,
  connectCloudflare,
  disconnectCloudflare,
  getRelays,
  type Relays,
  setRelays,
} from "@vandra/app";
import { useEffect, useRef, useState } from "react";
import { t } from "../shared/messages.ts";
import type { CloudflarePlace } from "./cloudflare.ts";

export function useRelays(client: Remote) {
  const [relays, setState] = useState<Relays>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const changeRef = useRef<(change: () => Promise<Relays>) => Promise<boolean>>(async () => false);
  useEffect(() => {
    let active = true;
    let reading = false;
    let saving = false;
    let queued = false;
    let revision = 0;
    // While a Worker deploys, the Node is asked every second.
    let deploying = false;
    let since = 0;
    const keep = (result: Relays) => {
      deploying = result.cloudflare?.state === CloudflareState.DEPLOYING;
      setState(result);
    };
    const fail = (e: unknown) => {
      setError(t("relay.failed", { error: e instanceof Error ? e.message : String(e) }));
    };
    const refresh = async () => {
      if (saving) return;
      if (reading) {
        queued = true;
        return;
      }
      reading = true;
      const current = revision;
      try {
        const result = await getRelays(client);
        if (active && current === revision) {
          keep(result);
          setError("");
        }
      } catch (e) {
        if (active && current === revision) fail(e);
      } finally {
        reading = false;
        if (active && queued) {
          queued = false;
          void refresh();
        }
      }
    };
    changeRef.current = async (change) => {
      if (saving) return false;
      saving = true;
      revision++;
      setBusy(true);
      setError("");
      try {
        const result = await change();
        if (!active) return false;
        keep(result);
        saving = false;
        void refresh();
        return true;
      } catch (e) {
        if (active) fail(e);
        return false;
      } finally {
        saving = false;
        if (active) setBusy(false);
      }
    };
    const visible = () => {
      if (document.visibilityState !== "visible") return;
      since = 0;
      void refresh();
    };
    const tick = () => {
      since++;
      if (deploying || since >= 5) visible();
    };
    void refresh();
    const timer = setInterval(tick, 1000);
    document.addEventListener("visibilitychange", visible);
    return () => {
      active = false;
      clearInterval(timer);
      document.removeEventListener("visibilitychange", visible);
      changeRef.current = async () => false;
    };
  }, [client]);
  const change = (call: () => Promise<Relays>) => changeRef.current(call);
  return {
    relays,
    error,
    busy,
    save: (urls: string[]) => change(() => setRelays(client, urls)),
    // connect answers the Node's reply, or undefined if it failed.
    connect: async (token: string, account?: string, place?: CloudflarePlace) => {
      let answer: CloudflareConnect | undefined;
      const ok = await change(async () => {
        answer = await connectCloudflare(client, token, account, place);
        return answer.relays ?? (await getRelays(client));
      });
      return ok ? answer : undefined;
    },
    disconnect: (deleteWorker: boolean) => change(() => disconnectCloudflare(client, deleteWorker)),
    // cancel stops a deploy under way, or clears a failed one.
    cancel: () => change(() => cancelCloudflare(client)),
  };
}
