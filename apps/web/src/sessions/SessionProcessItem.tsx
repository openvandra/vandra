import type { Remote } from "@bowl42/keywire/state";
import { PlayIcon, StopCircleIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { type Agent, type AppCommands, PROCESSES, type Session, SessionState } from "@vandra/app";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import { useCollection } from "../node/hooks.ts";
import { t } from "../shared/messages.ts";

// SessionProcessItem stops a conversation's agent process while the Node
// lists one running for it, and starts it while it lists none and the
// conversation, at rest, has one to resume; nothing for an agent that
// keeps no process of a conversation's own.
export function SessionProcessItem({
  client,
  commands,
  session,
  agent,
}: {
  client: Remote;
  commands: AppCommands;
  session: Session;
  agent: Agent | undefined;
}) {
  const rows = useCollection(client, PROCESSES);
  if (!agent?.stops || !rows) return null;
  if (rows.some((r) => r.id === session.id)) {
    return (
      <DropdownMenuItem onClick={() => void commands.stopSession(session.id)}>
        <HugeiconsIcon icon={StopCircleIcon} strokeWidth={2} />
        {t("session.stopProcess")}
      </DropdownMenuItem>
    );
  }
  if (!session.native || session.state !== SessionState.IDLE) return null;
  return (
    <DropdownMenuItem onClick={() => void commands.startSession(session.id)}>
      <HugeiconsIcon icon={PlayIcon} strokeWidth={2} />
      {t("session.startProcess")}
    </DropdownMenuItem>
  );
}
