import type { Remote } from "@openvandra/keywire/state";
import { type Invite, openInvite } from "@vandra/app";
import { useCallback, useEffect, useRef, useState } from "react";
import { AgentAppHeader } from "@/components/agent-app/agent-app";
import { AgentAppPage } from "@/components/agent-app/agent-app-project";
import { t } from "../shared/messages.ts";
import { DeviceArrivals } from "./DeviceArrivals.tsx";
import { networkBack } from "./devicesBack.ts";
import { PairCode } from "./PairCode.tsx";
import { useDeviceArrivals } from "./useDeviceArrivals.ts";

// PairPage pairs a device with the Network, under the Network page.
export function PairPage({ client }: { client: Remote }) {
  const arrivals = useDeviceArrivals(client, true, true);
  const [invite, setInvite] = useState<Invite>();
  const [error, setError] = useState("");
  const request = useRef(0);
  const newCode = useCallback(async () => {
    const current = ++request.current;
    setInvite(undefined);
    setError("");
    try {
      const next = await openInvite(client);
      if (current === request.current) setInvite(next);
    } catch (e) {
      if (current === request.current)
        setError(t("devices.failed", { error: e instanceof Error ? e.message : String(e) }));
    }
  }, [client]);
  useEffect(() => {
    void newCode();
    return () => {
      request.current++;
    };
  }, [newCode]);
  return (
    <>
      <AgentAppHeader />
      <AgentAppPage title={t("devices.pair")} back={networkBack}>
        <PairCode invite={invite} error={error} onNewCode={() => void newCode()} />
        <DeviceArrivals devices={arrivals} />
      </AgentAppPage>
    </>
  );
}
