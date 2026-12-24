import { Undo02Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Agent, Provider } from "@vandra/app";
import { Button } from "@/components/ui/button";
import { Field, FieldGroup, FieldLabel, FieldTitle } from "@/components/ui/field";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { cn } from "@/lib/utils";
import { t } from "../shared/messages.ts";
import { agentIcon } from "./agentIcon.tsx";
import {
  type DefaultRow,
  type DefaultsForm,
  effectiveRow,
  levelsOf,
  rowOf,
  rowOverridden,
  withModel,
  withRow,
} from "./childDefaults.ts";
import { ModelPicker } from "./ModelPicker.tsx";

// A Select's value for an unset choice, which it needs not empty.
const unset = "\u0000";

// ChildDefaultsRows edit what sessions agents start run: the agent, then
// each agent's model and effort. Given network, they edit a project's
// override of it: a part the project does not set shows the Network's,
// dimmed, and one it sets can go back to it.
export function ChildDefaultsRows({
  form,
  onChange,
  agents,
  providers,
  network,
}: {
  form: DefaultsForm;
  onChange: (next: DefaultsForm) => void;
  agents: Agent[];
  providers: Provider[];
  network?: DefaultsForm;
}) {
  const agentOwn = !network || form.agent !== "";
  const agent = form.agent || network?.agent || "";
  const agentItems = [
    { value: unset, label: t("childDefaults.sameAgent") },
    ...agents.map((a) => ({ value: a.id, label: a.name || a.id })),
  ];
  return (
    <FieldGroup>
      <Field orientation="responsive">
        <FieldLabel>{t("childDefaults.agent")}</FieldLabel>
        <div className="flex min-w-0 items-center gap-2">
          <Select
            items={agentItems}
            value={agent || unset}
            onValueChange={(v) => {
              if (typeof v === "string") onChange({ ...form, agent: v === unset ? "" : v });
            }}
          >
            <SelectTrigger
              className={cn("w-full min-w-0", !agentOwn && "opacity-60")}
              aria-label={t("childDefaults.agent")}
            >
              <SelectValue>
                {agent ? (
                  <span className="flex items-center gap-2">
                    {agentIcon(agent)}
                    {agentItems.find((i) => i.value === agent)?.label ?? agent}
                  </span>
                ) : (
                  t("childDefaults.sameAgent")
                )}
              </SelectValue>
            </SelectTrigger>
            <SelectContent>
              {agentItems.map((i) => (
                <SelectItem key={i.value} value={i.value}>
                  {i.value !== unset && agentIcon(i.value)}
                  {i.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          {network && <Follows own={agentOwn} onReset={() => onChange({ ...form, agent: "" })} />}
        </div>
      </Field>
      <FieldTitle className="text-muted-foreground text-xs">
        {t("childDefaults.modelAndEffort")}
      </FieldTitle>
      {agents.map((a) => (
        <AgentRow
          key={a.id}
          agent={a}
          providers={providers}
          form={form}
          network={network}
          onChange={(row) => onChange(withRow(form, a.id, row))}
        />
      ))}
    </FieldGroup>
  );
}

function AgentRow({
  agent,
  providers,
  form,
  network,
  onChange,
}: {
  agent: Agent;
  providers: Provider[];
  form: DefaultsForm;
  network: DefaultsForm | undefined;
  onChange: (row: DefaultRow) => void;
}) {
  const own = rowOf(form, agent.id);
  const shown = network ? effectiveRow(form, network, agent.id) : undefined;
  const row = shown?.row ?? own;
  const levels = levelsOf(agent, providers, row.model);
  const name = agent.name || agent.id;
  const effortItems = [
    { value: unset, label: t("childDefaults.auto") },
    ...levels.map((l) => ({ value: l.value, label: l.label })),
  ];
  const overridden = !network || rowOverridden(form, agent.id);
  return (
    <Field orientation="responsive">
      <FieldLabel>
        <span className="flex items-center gap-2">
          {agentIcon(agent.id)}
          {name}
        </span>
      </FieldLabel>
      <div className="flex min-w-0 items-center gap-2">
        <div className={cn("flex min-w-0 flex-1 items-center gap-2", !overridden && "opacity-60")}>
          <ModelPicker
            agent={agent}
            providers={providers}
            value={{
              provider: row.model?.provider ?? "",
              model: row.model?.model ?? "",
              effort: "",
            }}
            field
            unset={{
              label: t("childDefaults.auto"),
              chosen: row.model === undefined,
              choose: () => onChange({ effort: own.effort }),
            }}
            onValueChange={(c) =>
              onChange(withModel(agent, providers, own, { provider: c.provider, model: c.model }))
            }
          />
          {levels.length > 0 && (
            <Select
              items={effortItems}
              value={row.effort || unset}
              onValueChange={(v) => {
                if (typeof v === "string") onChange({ ...own, effort: v === unset ? "" : v });
              }}
            >
              <SelectTrigger
                className="shrink-0"
                aria-label={t("childDefaults.effortOf", { agent: name })}
              >
                <SelectValue>
                  {effortItems.find((i) => i.value === (row.effort || unset))?.label ?? row.effort}
                </SelectValue>
              </SelectTrigger>
              <SelectContent sheetTitle={t("childDefaults.effortOf", { agent: name })}>
                {effortItems.map((i) => (
                  <SelectItem key={i.value} value={i.value}>
                    {i.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          )}
        </div>
        {network && <Follows own={overridden} onReset={() => onChange({ effort: "" })} />}
      </div>
    </Field>
  );
}

// Follows says a part follows the Network, or has the project's own go
// back to it.
function Follows({ own, onReset }: { own: boolean; onReset: () => void }) {
  return own ? (
    <Button
      type="button"
      variant="ghost"
      size="icon-xs"
      aria-label={t("childDefaults.reset")}
      title={t("childDefaults.reset")}
      onClick={onReset}
    >
      <HugeiconsIcon icon={Undo02Icon} strokeWidth={2} />
    </Button>
  ) : (
    <span className="shrink-0 text-muted-foreground text-xs">{t("childDefaults.network")}</span>
  );
}
