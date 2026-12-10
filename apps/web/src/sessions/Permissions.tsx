import { Shield01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { type Agent, PermissionRisk } from "@vandra/app";
import { ComposerModePicker } from "@/components/composer-select";
import { t } from "../shared/messages.ts";
import { defaultPermission } from "./draftChoices.ts";

export const levelIcon = <HugeiconsIcon icon={Shield01Icon} strokeWidth={2} />;

// levelOf is the level a session runs at: the one picked, else the
// agent's default.
const levelOf = (agent: Agent, value: string) => value || defaultPermission(agent);

// levelName names the level a session runs at.
export function levelName(agent: Agent, value: string): string {
  const id = levelOf(agent, value);
  return agent.permissions.find((l) => l.id === id)?.label || id;
}

// PermissionPicker picks the level an agent's session runs at.
export function PermissionPicker({
  agent,
  value,
  onValueChange,
  open,
  onOpenChange,
}: {
  agent: Agent | undefined;
  value: string;
  onValueChange: (level: string) => void;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
}) {
  if (!agent || agent.permissions.length === 0) return null;
  return (
    <ComposerModePicker
      modes={agent.permissions.map((l) => ({
        value: l.id,
        label: l.label,
        description: l.description,
        icon: levelIcon,
        // A level that does anything without asking shows in red.
        ...(l.risk === PermissionRisk.FULL ? { tone: "destructive" as const } : {}),
      }))}
      value={levelOf(agent, value)}
      onValueChange={onValueChange}
      title={t("permission.label")}
      label={(mode) => `${t("permission.label")}: ${mode}`}
      {...(open !== undefined ? { open } : {})}
      {...(onOpenChange ? { onOpenChange } : {})}
    />
  );
}
