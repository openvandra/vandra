import type { Remote } from "@bowl42/keywire/state";
import { openTerminal } from "@vandra/app";
import { useCallback } from "react";
import { AgentAppHeader } from "@/components/agent-app/agent-app";
import { t } from "../shared/messages.ts";
import SessionTerminal from "./SessionTerminal.tsx";

export default function NativeTerminal({
  client,
  agent,
  name,
}: {
  client: Remote;
  agent: string;
  name: string;
}) {
  const connect = useCallback(() => openTerminal(client, { agent }), [client, agent]);
  return (
    <>
      <AgentAppHeader title={t("terminal.title", { name })} />
      <div className="min-h-0 flex-1">
        <SessionTerminal connect={connect} native />
      </div>
    </>
  );
}
