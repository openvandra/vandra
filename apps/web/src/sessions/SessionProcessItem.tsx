import { PlayIcon, StopCircleIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { CommandOutcome, Remote } from "@openvandra/keywire/state";
import { type Agent, type AppCommands, PROCESSES, type Session, SessionState } from "@vandra/app";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import { toast } from "@/components/ui/toast";
import { useCollection } from "../node/hooks.ts";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";

// said shows why the Node refused a stop or start.
async function said(sent: Promise<CommandOutcome>) {
  const out = await sent;
  if (!out.accepted)
    toast.add({ title: privateText(t("command.rejected", { message: out.message })) });
}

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
      <DropdownMenuItem onClick={() => void said(commands.stopSession(session.id))}>
        <HugeiconsIcon icon={StopCircleIcon} strokeWidth={2} />
        {t("session.stopProcess")}
      </DropdownMenuItem>
    );
  }
  if (!session.native || session.state !== SessionState.IDLE) return null;
  return (
    <DropdownMenuItem onClick={() => void said(commands.startSession(session.id))}>
      <HugeiconsIcon icon={PlayIcon} strokeWidth={2} />
      {t("session.startProcess")}
    </DropdownMenuItem>
  );
}
