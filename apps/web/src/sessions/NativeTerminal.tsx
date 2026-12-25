import type { Remote } from "@openvandra/keywire/state";
import { openTerminal } from "@vandra/app";
import { useCallback } from "react";
import { AgentAppHeader } from "@/components/agent-app/agent-app";
import type { Project } from "./projects.ts";
import SessionTerminal from "./SessionTerminal.tsx";

export default function NativeTerminal({
  client,
  session,
  title,
  ...location
}: {
  client: Remote;
  session: string;
  title: React.ReactNode;
  project?: Project;
  projectHref?: string;
}) {
  const connect = useCallback(
    () => openTerminal(client, { session, native: true }),
    [client, session],
  );
  return (
    <>
      <AgentAppHeader title={title} {...location} />
      <div className="min-h-0 flex-1">
        <SessionTerminal connect={connect} native />
      </div>
    </>
  );
}
