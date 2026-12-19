import { type AppCommands, type Device, renameNode } from "@vandra/app";
import { useState } from "react";
import { FieldDialog } from "@/components/field-dialog";
import { Field, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import type { NodeClient } from "../node/nodes.ts";
import { t } from "../shared/messages.ts";
import { deviceName } from "./devices.ts";

export function RenameMachineDialog({ node, onClose }: { node: NodeClient; onClose: () => void }) {
  return (
    <RenameDialog
      current={node.entry.name}
      title={t("machine.rename")}
      saveName={async (name) => {
        await renameNode(node.client, name);
        return undefined;
      }}
      onClose={onClose}
    />
  );
}

export function RenameDeviceDialog({
  device,
  commands,
  onClose,
}: {
  device: Device;
  commands: AppCommands;
  onClose: () => void;
}) {
  return (
    <RenameDialog
      current={device.name}
      title={t("devices.renameTitle")}
      onClose={onClose}
      saveName={async (name) => {
        const out = await commands.renameDevice(device.key, name);
        if (!out.accepted) return t("command.rejected", { message: out.message });
      }}
    />
  );
}

function RenameDialog({
  current,
  title,
  saveName,
  onClose,
}: {
  current: string;
  title: string;
  saveName: (name: string) => Promise<undefined | string>;
  onClose: () => void;
}) {
  const [typed, setTyped] = useState(current);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const name = deviceName(typed);
  const save = async () => {
    if (!name) return;
    if (name === current) return onClose();
    setBusy(true);
    setError("");
    try {
      const problem = await saveName(name);
      if (problem) return setError(problem);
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
