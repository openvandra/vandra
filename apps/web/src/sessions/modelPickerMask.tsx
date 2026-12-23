import type { ModelGroup } from "@/components/model-picker";
import { Masked } from "../shared/Masked.tsx";
import { maskText, placeholder } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { NodeIcon } from "../shared/NodeIcon.tsx";
import type { BridgeMachine } from "./useBridging.ts";

// Search headings reuse the plain place label. Keep an ordinal there and
// in the chooser so a reveal in one place stays local to that button.
export function pickerPlace(machine: BridgeMachine, index: number, masked: boolean) {
  const label = (name: string) =>
    machine.node.startsWith("exit:") ? t("exits.through", { machine: name }) : name;
  const icon = <NodeIcon os={machine.os} />;
  if (!masked) return { icon, label: label(machine.name) };
  return {
    label: `#${index + 1}`,
    icon: (
      <>
        {icon}
        <Masked value={label(machine.name)} replacement={label(placeholder)} />
      </>
    ),
  };
}

export function maskedGroup(group: ModelGroup, machine: string | undefined): ModelGroup {
  const label = maskText(group.label);
  const identifier = <Masked key={group.id} value={group.label} replacement={label} />;
  return {
    ...group,
    ...(label === group.label
      ? {}
      : {
          label: t("draft.provider"),
          labelEnd: (
            <>
              <span className="min-w-0 truncate">{identifier}</span>
              {group.labelEnd}
            </>
          ),
          // The single group list and touch detail page omit labelEnd.
          header: (
            <>
              <div className="min-w-0 truncate text-sm">{identifier}</div>
              {group.header}
            </>
          ),
        }),
    // A subtitle can also carry the Exit's storage and process warnings.
    ...(typeof group.subtitle === "string" && machine
      ? {
          subtitle: group.place?.startsWith("exit:")
            ? group.subtitle.replace(machine, placeholder)
            : t("model.on", { machine: placeholder }),
        }
      : {}),
    models: group.models.map((model) => ({
      ...model,
      label: maskText(model.label),
      ...(model.badge ? { badge: maskText(model.badge) } : {}),
      ...(model.detail ? { detail: maskText(model.detail) } : {}),
    })),
  };
}
