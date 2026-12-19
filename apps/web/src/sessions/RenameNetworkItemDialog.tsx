import { useState } from "react";
import { FieldDialog } from "@/components/field-dialog";
import { Field, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import { deviceName } from "./devices.ts";

export function RenameNetworkItemDialog({
  current,
  validate,
  title,
  saveName,
  onClose,
}: {
  current: string;
  validate?: (typed: string) => string | undefined;
  title: string;
  saveName: (name: string) => Promise<undefined | string>;
  onClose: () => void;
}) {
  const masked = useMasking();
  const [typed, setTyped] = useState(current);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const validation = validate?.(typed);
  const problem = validation || error;
  const name = deviceName(typed);
  const save = async () => {
    if (!name || validation) return;
    if (name === current) return onClose();
    setBusy(true);
    setError("");
    try {
      const failure = await saveName(name);
      if (failure) return setError(failure);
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
      title={title}
      onSave={() => void save()}
      canSave={!!name && !validation}
      pending={busy}
      labels={{ save: t("devices.rename"), cancel: t("dialog.cancel") }}
    >
      <Field data-invalid={!!problem}>
        <FieldLabel htmlFor="device-name">{t("devices.name")}</FieldLabel>
        <Input
          type={masked ? "password" : "text"}
          id="device-name"
          value={typed}
          maxLength={64}
          autoComplete="off"
          onChange={(e) => {
            setError("");
            setTyped(e.target.value);
          }}
        />
        {problem && <PrivateError>{problem}</PrivateError>}
      </Field>
    </FieldDialog>
  );
}
