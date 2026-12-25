import { SmartPhone01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import type { NodeIdentity } from "@vandra/app";
import { useState } from "react";
import { AgentAppRailItem } from "@/components/agent-app/agent-app-rail";
import { t } from "../shared/messages.ts";
import { HandoffDialog } from "./HandoffDialog.tsx";

// Handoff is the conversation open, to go on with on a phone.
export type Handoff = { client: Remote; session: string; machine: NodeIdentity };

// RailHandoff, at the foot of the rail in place of a phone's invite while a
// conversation is open, shows a code that opens it on a phone.
export function RailHandoff({ handoff }: { handoff: Handoff }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <AgentAppRailItem
        icon={<HugeiconsIcon icon={SmartPhone01Icon} strokeWidth={2} />}
        label={t("handoff.action")}
        onClick={() => setOpen(true)}
      />
      <HandoffDialog open={open} onOpenChange={setOpen} {...handoff} />
    </>
  );
}
