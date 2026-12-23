import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import type { QuotaSession, QuotaSource } from "./quotaSources.ts";

// OtherAgentDialog confirms moving sessions to another agent's source:
// their turns are then answered by that agent's default model.
export function OtherAgentDialog({
  sessions,
  to,
  agent,
  onClose,
  onConfirm,
}: {
  sessions: QuotaSession[];
  // to is the source they move to; while undefined, it is closed.
  to: QuotaSource | undefined;
  // agent is to's agent's name.
  agent: string;
  onClose: () => void;
  onConfirm: () => void;
}) {
  const masked = useMasking();
  return (
    <AlertDialog
      open={!masked && to !== undefined}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t("quota.otherAgentTitle")}</AlertDialogTitle>
          <AlertDialogDescription>
            {sessions.map((s) => s.title || s.id).join(", ")} → {agent} · {to?.name}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{t("dialog.cancel")}</AlertDialogCancel>
          <AlertDialogAction onClick={onConfirm}>{t("quota.switch")}</AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
