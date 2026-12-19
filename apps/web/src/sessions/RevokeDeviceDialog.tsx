import type { AppCommands, Device } from "@vandra/app";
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
import { Masked } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";

export function RevokeDeviceDialog({
  device,
  ownKey,
  commands,
  onClose,
}: {
  device: Device;
  ownKey: string;
  commands: AppCommands;
  onClose: () => void;
}) {
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const revoke = async () => {
    setBusy(true);
    setError("");
    try {
      const out = await commands.revokeDevice(device.key);
      if (!out.accepted) return setError(t("command.rejected", { message: out.message }));
      onClose();
    } catch (e) {
      setError(t("devices.failed", { error: e instanceof Error ? e.message : String(e) }));
    } finally {
      setBusy(false);
    }
  };
  return (
    <AlertDialog open onOpenChange={(open) => !open && onClose()}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t("devices.revokeTitle")}</AlertDialogTitle>
          <AlertDialogDescription>
            {t(device.key === ownKey ? "devices.revokeSelf" : "devices.revokeHint")}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <p className="break-all font-mono text-sm">
          <Masked value={device.key} />
        </p>
        {error && <FieldError>{error}</FieldError>}
        <AlertDialogFooter>
          <AlertDialogCancel>{t("dialog.cancel")}</AlertDialogCancel>
          <AlertDialogAction variant="destructive" disabled={busy} onClick={() => void revoke()}>
            {t("devices.revoke")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
