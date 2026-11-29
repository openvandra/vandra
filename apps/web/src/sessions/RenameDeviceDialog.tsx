import type { AppCommands, Device } from "@vandra/app";
import { useState } from "react";
import { FieldDialog } from "@/components/field-dialog";
import { Field, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { t } from "../shared/messages.ts";
import { deviceName } from "./devices.ts";

// RenameDeviceDialog names a paired device anew, for the whole Network.
export function RenameDeviceDialog({
  device,
  commands,
  onClose,
}: {
  device: Device;
  commands: AppCommands;
  onClose: () => void;
}) {
  const [typed, setTyped] = useState(device.name);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const name = deviceName(typed);
  const save = async () => {
    if (!name) return;
    if (name === device.name) return onClose();
    setBusy(true);
    setError("");
    try {
      const out = await commands.renameDevice(device.key, name);
      if (!out.accepted) return setError(t("command.rejected", { message: out.message }));
      onClose();
    } catch (err) {
      setError(t("devices.failed", { error: err instanceof Error ? err.message : String(err) }));
    } finally {
      setBusy(false);
    }
  };
  return (
    <FieldDialog
      open
      onOpenChange={(open) => !open && onClose()}
      title={t("devices.renameTitle")}
      onSave={() => void save()}
      canSave={!!name}
      pending={busy}
      labels={{ save: t("devices.rename"), cancel: t("dialog.cancel") }}
    >
      <Field data-invalid={!!error}>
        <FieldLabel htmlFor="device-name">{t("devices.name")}</FieldLabel>
        <Input
          id="device-name"
          value={typed}
          maxLength={64}
          autoComplete="off"
          onChange={(e) => setTyped(e.target.value)}
        />
        {error && <FieldError>{error}</FieldError>}
      </Field>
    </FieldDialog>
  );
}
