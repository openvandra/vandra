import { Shield01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { type Agent, PermissionRisk } from "@vandra/app";
import { ComposerModePicker } from "@/components/composer-select";
import { t } from "../shared/messages.ts";
import { defaultPermission } from "./draftChoices.ts";

export const levelIcon = <HugeiconsIcon icon={Shield01Icon} strokeWidth={2} />;

const dangerousLevelId = "dangerous";

// levelOf is the level a session runs at: the one picked, else the
// agent's default.
const levelOf = (agent: Agent, value: string) => value || defaultPermission(agent);

// levelName names the level a session runs at.
export function levelName(agent: Agent, value: string): string {
  const id = levelOf(agent, value);
  return agent.permissions.find((l) => l.id === id)?.label || id;
}

// permissionPickerNotice scopes the next-message warning to agent-managed
// levels when a running agent lacks livePermission, making the immediate
// approval behavior of Dangerous explicit when the agent offers it.
export function permissionPickerNotice(agent: Agent, running: boolean): string | undefined {
  if (!running || agent.livePermission) return undefined;
  const name = agent.name || agent.id;
  if (agent.permissions.some((l) => l.id === dangerousLevelId)) {
    return t("permission.nextTurnAgentManagedNote", { agent: name });
  }
  return t("permission.nextTurnNote", { agent: name });
}

// permissionOptionDescription appends the immediate-approval warning to
// Dangerous before selection on a running turn.
export function permissionOptionDescription(
  level: Agent["permissions"][number],
  current: string,
  running: boolean,
): string {
  const base = level.description;
  if (running && level.id === dangerousLevelId && current !== dangerousLevelId) {
    const immediate = t("permission.dangerousImmediate");
    return base ? `${base} ${immediate}` : immediate;
  }
  return base;
}

// PermissionPicker picks the level an agent's session runs at.
export function PermissionPicker({
  agent,
  value,
  onValueChange,
  running = false,
  open,
  onOpenChange,
}: {
  agent: Agent | undefined;
  value: string;
  onValueChange: (level: string) => void;
  running?: boolean;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
}) {
  if (!agent || agent.permissions.length === 0) return null;
  const current = levelOf(agent, value);
  const notice = permissionPickerNotice(agent, running);
  return (
    <ComposerModePicker
      modes={agent.permissions.map((l) => ({
        value: l.id,
        label: l.label,
        description: permissionOptionDescription(l, current, running),
        icon: levelIcon,
        // A level that does anything without asking shows in red.
        ...(l.risk === PermissionRisk.FULL ? { tone: "destructive" as const } : {}),
      }))}
      value={current}
      onValueChange={onValueChange}
      title={notice ? `${t("permission.label")} · ${notice}` : t("permission.label")}
      label={(mode) =>
        notice
          ? `${t("permission.label")}: ${mode} · ${notice}`
          : `${t("permission.label")}: ${mode}`
      }
      {...(open !== undefined ? { open } : {})}
      {...(onOpenChange ? { onOpenChange } : {})}
    />
  );
}
