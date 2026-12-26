import { RefreshIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import {
  type Agent,
  listProviderModels,
  type ProviderModelList,
  type ProviderTarget,
} from "@vandra/app";
import { useState } from "react";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Item, ItemContent, ItemGroup, ItemMeta, ItemTitle } from "@/components/ui/item";
import { Spinner } from "@/components/ui/spinner";
import { Switch } from "@/components/ui/switch";
import { cn } from "@/lib/utils";
import { t } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import {
  allChosen,
  type Chosen,
  choseAll,
  type Listed,
  listedModels,
  matching,
  maxChosen,
  toggled,
} from "./providerModels.ts";
import { agentNames, agentsOf } from "./providers.ts";

// shownAtMost bounds the rows: a router lists hundreds; the filter finds
// the rest.
const shownAtMost = 60;
const filterFrom = 10;

type Ask = {
  id: string;
  target: ProviderTarget;
  dialects: string[];
  secret: string;
  noKey: boolean;
};

// ProviderModels chooses the models a provider offers through each of its
// dialects, from those listed for it or typed in; with none chosen, it
// offers all listed. client is the Node that lists them, none while it
// cannot be asked; ready says the target resolves, saved that the Node
// can ask with the key it keeps, and listed is what it last found.
export function ProviderModels({
  client,
  agents,
  ask,
  ready,
  saved,
  listed,
  chosen,
  onChange,
}: {
  client: Remote | undefined;
  agents: Agent[];
  ask: Ask;
  ready: boolean;
  saved: boolean;
  listed?: Listed;
  chosen: Chosen;
  onChange: (chosen: Chosen) => void;
}) {
  const [list, setList] = useState<ProviderModelList>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [filter, setFilter] = useState("");
  const [typed, setTyped] = useState("");
  const able =
    client !== undefined &&
    ready &&
    ask.dialects.length > 0 &&
    (saved || ask.secret !== "" || ask.noKey);
  // Asked for only when wanted: a long list is slow to come.
  const fetchModels = async () => {
    if (!client) return;
    setBusy(true);
    setError("");
    try {
      setList(await listProviderModels(client, ask));
    } catch (e) {
      setError(e instanceof Error ? e.message.replace(/^protocol: \w+: /, "") : String(e));
    }
    setBusy(false);
  };
  const served = ask.dialects;
  // A dialect is named by the agents that speak it.
  const named = (d: string) => agentNames(agentsOf(d, agents)) || d;
  const fetched =
    list && Object.fromEntries(Object.entries(list.listed).map(([d, m]) => [d, m.ids]));
  // A failed dialect keeps its last saved list. A successful empty list clears it.
  const models = listedModels({ ...(saved && !ask.secret && listed), ...fetched }, chosen, served);
  const of = (d: string) => chosen[d] ?? [];
  const offersListed = served.every((d) => of(d).length === 0);
  const found = matching(models, filter);
  const shown = found.slice(0, shownAtMost);
  // All found, not only those shown, for each dialect that can offer them.
  const foundFor = (d: string) => found.filter((m) => m.dialects.includes(d)).map((m) => m.id);
  const failures = [
    ...Object.entries(list?.errors ?? {}).map(([d, e]) =>
      t("providers.modelsFailed", { api: named(d), error: e }),
    ),
    error,
  ].filter(Boolean);
  const add = () => {
    const model = typed.trim();
    if (model)
      onChange(
        served.reduce((c, d) => ((c[d] ?? []).includes(model) ? c : toggled(c, d, model)), chosen),
      );
    setTyped("");
  };
  const full = served.every((d) => of(d).length >= maxChosen);
  return (
    <AgentAppProjectSection
      title={t("providers.models")}
      description={
        <span className="tabular-nums">
          {offersListed
            ? t("providers.allModels", { n: models.length })
            : served
                .map((d) =>
                  served.length > 1
                    ? `${named(d)} ${of(d).length}/${maxChosen}`
                    : `${of(d).length}/${maxChosen}`,
                )
                .join(" · ")}
        </span>
      }
      action={
        <Button
          type="button"
          variant="ghost"
          size="sm"
          disabled={!able || busy}
          onClick={fetchModels}
        >
          {busy ? <Spinner /> : <HugeiconsIcon icon={RefreshIcon} strokeWidth={2} />}
          {t("providers.fetchModels")}
        </Button>
      }
    >
      <div className="flex flex-col gap-2">
        {failures.map((f) => (
          <PrivateError key={f}>{f}</PrivateError>
        ))}
        {models.length > filterFrom && (
          <Input
            type="search"
            value={filter}
            placeholder={t("providers.filterModels")}
            aria-label={t("providers.filterModels")}
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => setFilter(e.target.value)}
          />
        )}
        {shown.length > 0 && (
          <ItemGroup>
            {found.length > 1 && (
              <Item size="compact" role="listitem">
                <ItemContent className="min-w-0">
                  <ItemTitle className="font-normal text-muted-foreground">
                    {t("providers.allModels", { n: found.length })}
                  </ItemTitle>
                </ItemContent>
                {served.length === 1 && (
                  <ItemMeta className="max-sm:hidden">{named(served[0]!)}</ItemMeta>
                )}
                {served.map((d) => {
                  const ids = foundFor(d);
                  return (
                    <span key={d} className="flex items-center gap-2">
                      {served.length > 1 && (
                        <span className="text-muted-foreground text-xs max-sm:hidden">
                          {named(d)}
                        </span>
                      )}
                      <Switch
                        checked={allChosen(chosen, d, ids)}
                        disabled={ids.length === 0}
                        aria-label={`${t("providers.allModels", { n: ids.length })} · ${named(d)}`}
                        onCheckedChange={(on) => onChange(choseAll(chosen, d, ids, on))}
                      />
                    </span>
                  );
                })}
              </Item>
            )}
            {shown.map((m) => (
              <Item key={m.id} size="compact" role="listitem">
                <ItemContent className="min-w-0">
                  <ItemTitle className="truncate font-mono font-normal">{m.id}</ItemTitle>
                </ItemContent>
                {served.length === 1 && (
                  <ItemMeta className="max-sm:hidden">{named(served[0]!)}</ItemMeta>
                )}
                {served.map((d) => {
                  const on = of(d).includes(m.id);
                  // A column per dialect, empty where it cannot be offered.
                  const here = m.dialects.includes(d);
                  return (
                    <span
                      key={d}
                      aria-hidden={!here || undefined}
                      className={cn("flex items-center gap-2", !here && "invisible")}
                    >
                      {served.length > 1 && (
                        <span className="text-muted-foreground text-xs max-sm:hidden">
                          {named(d)}
                        </span>
                      )}
                      <Switch
                        checked={on}
                        disabled={!here || (!on && of(d).length >= maxChosen)}
                        aria-label={`${m.id} · ${named(d)}`}
                        onCheckedChange={() => onChange(toggled(chosen, d, m.id))}
                      />
                    </span>
                  );
                })}
              </Item>
            ))}
          </ItemGroup>
        )}
        <Input
          value={typed}
          placeholder={t("providers.addModel")}
          aria-label={t("providers.addModel")}
          autoComplete="off"
          spellCheck={false}
          disabled={full}
          onChange={(e) => setTyped(e.target.value)}
          onKeyDown={(e) => {
            if (e.key !== "Enter") return;
            e.preventDefault();
            add();
          }}
          onBlur={add}
        />
      </div>
    </AgentAppProjectSection>
  );
}
