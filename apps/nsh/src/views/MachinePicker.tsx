import { t } from "./messages.ts";
import type { NetworkMachine } from "./NetworkPage.tsx";
import { WorkspaceChoice } from "./WorkspaceChoice.tsx";

export function MachinePicker(props: {
  machines: NetworkMachine[];
  value: string | null;
  onValueChange: (key: string) => void;
  disabled?: boolean;
  class?: string;
  open?: boolean;
  onOpenChange?: (event: { open: boolean }) => void;
}) {
  return (
    <WorkspaceChoice
      testID="machine-picker"
      class={props.class}
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t("draft.machine")}
      value={props.value}
      onValueChange={props.onValueChange}
      disabled={props.disabled}
      items={props.machines.map((machine) => ({
        value: machine.id,
        label: machine.name,
        disabled: machine.connection !== "connected",
        ...(machine.connection !== "connected"
          ? {
              detail: t(
                machine.connection === "connecting" ? "connection.connecting" : "draft.offline",
              ),
            }
          : {}),
      }))}
    />
  );
}
