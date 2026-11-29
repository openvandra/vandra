import { installUpdate } from "@vandra/app";
import { useState } from "react";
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
import type { NodeClient } from "../node/nodes.ts";
import { t } from "../shared/messages.ts";
import { updateEach, updateOrder } from "./update.ts";

// useUpdateInstall asks Nodes to install their releases, the one this
// client goes through last, and keeps why each failed; those that refused
// for running agent turns wait in its dialog, to ask again with force.
export function useUpdateInstall(entryKey: string) {
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [running, setRunning] = useState<NodeClient[]>([]);
  const [busy, setBusy] = useState(false);
  const install = async (targets: NodeClient[], force = false) => {
    setBusy(true);
    const result = await updateEach(
      updateOrder(targets, (n) => n.entry.key === entryKey),
      (n) => installUpdate(n.client, force),
    );
    setErrors((all) => {
      const next = { ...all };
      for (const n of targets) delete next[n.entry.key];
      for (const [n, why] of result.failed) next[n.entry.key] = why;
      return next;
    });
    setRunning(result.running);
    setBusy(false);
    return result;
  };
  const dialog = (
    <AlertDialog open={running.length > 0} onOpenChange={(open) => !open && setRunning([])}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t("update.runningTitle")}</AlertDialogTitle>
          <AlertDialogDescription>
            {t("update.runningHint", { name: running.map((n) => n.entry.name).join(", ") })}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{t("dialog.cancel")}</AlertDialogCancel>
          <AlertDialogAction variant="destructive" onClick={() => void install(running, true)}>
            {t("update.anyway")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
  return { install, errors, busy, dialog };
}
