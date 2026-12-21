import type { AppCommands, Device } from "@vandra/app";
import { t } from "../shared/messages.ts";
import { RenameNetworkItemDialog } from "./RenameNetworkItemDialog.tsx";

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
    <RenameNetworkItemDialog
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
