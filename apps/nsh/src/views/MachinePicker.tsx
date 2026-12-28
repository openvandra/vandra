import { computed } from "nsh";
import { t } from "./messages.ts";
import type { NetworkMachine } from "./NetworkPage.tsx";
import { NodeIcon } from "./NodeIcon.tsx";
import { WorkspaceChoice } from "./WorkspaceChoice.tsx";

export function disambiguatedMachineNames(
  machines: readonly Pick<NetworkMachine, "id" | "name">[],
): Map<string, string> {
  const byName = new Map<string, string[]>();
  for (const machine of machines) {
    const list = byName.get(machine.name) ?? [];
    list.push(machine.id);
    byName.set(machine.name, list);
  }
  const labels = new Map<string, string>();
  for (const machine of machines) {
    const siblings = byName.get(machine.name) ?? [machine.id];
    const duplicate = siblings.length > 1;
    const clean = machine.id.replace(/^exit:/, "");
    const prefix = clean.slice(0, 6);
    const collides = siblings.some(
      (other) => other !== machine.id && other.replace(/^exit:/, "").slice(0, 6) === prefix,
    );
    const suffix = collides ? clean.slice(-6) : prefix;
    labels.set(machine.id, duplicate && suffix ? `${machine.name} (${suffix})` : machine.name);
  }
  return labels;
}

export function MachinePicker(props: {
  machines: NetworkMachine[];
  value: string | null;
  showIcon?: boolean;
  onValueChange: (key: string) => void;
  disabled?: boolean;
  class?: string;
  open?: boolean;
  onOpenChange?: (event: { open: boolean }) => void;
}) {
  const labels = computed(() => disambiguatedMachineNames(props.machines));
  const items = () => {
    const nameMap = labels();
    return props.machines.map((machine) => ({
      value: machine.id,
      label: nameMap.get(machine.id) ?? machine.name,
      disabled: machine.connection !== "connected",
      ...(machine.connection !== "connected"
        ? {
            detail: t(
              machine.connection === "connecting" ? "connection.connecting" : "draft.offline",
            ),
          }
        : {}),
    }));
  };
  return (
    <WorkspaceChoice
      testID="machine-picker"
      triggerIcon={
        props.showIcon
          ? () => <NodeIcon os={props.machines.find((item) => item.id === props.value)?.os} />
          : undefined
      }
      class={props.class}
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t("draft.machine")}
      value={props.value}
      onValueChange={props.onValueChange}
      disabled={props.disabled}
      items={items()}
    />
  );
}
