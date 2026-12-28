import type { Agent } from "@vandra/app";
import { useSyncExternalStore } from "react";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { agentPermissions } from "../shared/agentPermissions.ts";
import { useMessages } from "../shared/useMessages.ts";
import { agentIcon } from "./agentIcon.tsx";

// A Select's value for an unset choice, which it needs not empty.
const unset = "\u0000";

// DefaultPermissionsSettings lets the user pin a default permission level
// (including Dangerous) per agent for manually started conversations on
// this device, overriding the last-used permission fallback.
export function DefaultPermissionsSettings({ agents }: { agents: Agent[] }) {
  const t = useMessages();
  const values = useSyncExternalStore(agentPermissions.subscribe, () => agentPermissions.all);
  const saveError = useSyncExternalStore(
    agentPermissions.subscribe,
    () => agentPermissions.saveError,
  );
  const configurable = agents.filter((a) => !a.terminal && a.permissions.length > 0);
  if (configurable.length === 0) return null;
  return (
    <AgentAppProjectSection title={t("defaultPermissions.title")}>
      <FieldGroup>
        <FieldDescription>{t("defaultPermissions.description")}</FieldDescription>
        {saveError && (
          <p role="alert" className="text-destructive text-sm">
            {t("defaultPermissions.saveFailed")}
          </p>
        )}
        {configurable.map((agent) => {
          const current = values[agent.id] ?? "";
          const valid = agent.permissions.some((p) => p.id === current) ? current : "";
          const items = [
            { value: unset, label: t("defaultPermissions.lastUsed") },
            ...agent.permissions.map((p) => ({ value: p.id, label: p.label || p.id })),
          ];
          const label = agent.name || agent.id;
          return (
            <Field key={agent.id} orientation="responsive">
              <FieldLabel className="flex items-center gap-2">
                {agentIcon(agent.id)}
                <span>{label}</span>
              </FieldLabel>
              <Select
                items={items}
                value={valid || unset}
                onValueChange={(v) => {
                  if (typeof v === "string") {
                    agentPermissions.set(agent.id, v === unset ? "" : v);
                  }
                }}
              >
                <SelectTrigger className="w-full min-w-0" aria-label={label}>
                  <SelectValue>
                    {items.find((i) => i.value === (valid || unset))?.label}
                  </SelectValue>
                </SelectTrigger>
                <SelectContent>
                  {items.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </Field>
          );
        })}
      </FieldGroup>
    </AgentAppProjectSection>
  );
}
