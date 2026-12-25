import { CpuIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import { decodeAgentProcess, PROCESSES } from "@vandra/app";
import { DropdownMenuLabel } from "@/components/ui/dropdown-menu";
import { useCollection } from "../node/hooks.ts";
import { t } from "../shared/messages.ts";
import { memoryText, processBytes } from "./agentProcess.ts";
import { relative } from "./PastSessions.tsx";

// ProcessLabel says, in a conversation's menu, whether an agent process
// runs for it now, with its memory and when it started; nothing until the
// Node has told, or where it cannot.
export function ProcessLabel({ client, session }: { client: Remote; session: string }) {
  const rows = useCollection(client, PROCESSES);
  if (!rows) return null;
  const row = rows.find((r) => r.id === session);
  const process = row ? decodeAgentProcess(row.data) : undefined;
  return (
    <DropdownMenuLabel className="flex items-center gap-2 font-normal">
      <HugeiconsIcon icon={CpuIcon} strokeWidth={2} className="size-3 shrink-0" />
      {process
        ? t("process.running", {
            memory: memoryText(processBytes(process)),
            since: relative(Number(process.startedMs)),
          })
        : t("process.none")}
    </DropdownMenuLabel>
  );
}
