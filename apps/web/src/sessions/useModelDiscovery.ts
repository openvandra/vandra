import type { Remote } from "@openvandra/keywire/state";
import { useEffect, useState } from "react";
import { discoverForPicker } from "./providerPlaces.ts";

type Client = Pick<Remote, "command">;

// A successful request leaves the catalog to the Node's normal model updates.
export function useModelDiscovery(client: Client | undefined, agent: string | undefined) {
  const [attempt, setAttempt] = useState(0);
  const [result, setResult] = useState<{
    client: Client;
    agent: string;
    attempt: number;
    failed: boolean;
  }>();
  useEffect(() => {
    setResult(undefined);
    if (!client || !agent) return;
    return discoverForPicker(client, agent, (status) =>
      setResult({ client, agent, attempt, failed: status === "failed" }),
    );
  }, [client, agent, attempt]);
  const current =
    result && result.client === client && result.agent === agent && result.attempt === attempt;
  return {
    loading: !!client && !!agent && !current,
    failed: current && result.failed,
    retry: () => setAttempt((n) => n + 1),
  };
}
