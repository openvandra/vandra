import { PlusSignIcon, RefreshIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import {
  type Agent,
  listProviderModels,
  type ProviderModelList,
  type ProviderModelMeta,
  ProviderModelMode,
  type ProviderTarget,
  refreshProviderModels,
} from "@vandra/app";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Spinner } from "@/components/ui/spinner";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { t } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import {
  compileModelPattern,
  formatContextWindow,
  freshModelIds,
  groupModelsByMaker,
  isFreeModel,
  markModelsSeen,
  patternMatchedIds,
} from "./modelOrder.ts";
import {
  addCustomModelIds,
  type Chosen,
  isModelPicked,
  type Listed,
  type ListedModel,
  listedModels,
  matching,
  maxChosen,
  pickAllModels,
  toggleModel,
} from "./providerModels.ts";
import { agentNames, agentsOf } from "./providers.ts";

const shownAtMost = 60;
const filterFrom = 12;

type Ask = {
  id: string;
  target: ProviderTarget;
  dialects: string[];
  secret: string;
  noKey: boolean;
};

type ModeKey = "all" | "picked" | "free" | "none";

function modeKey(m: ProviderModelMode): ModeKey {
  switch (m) {
    case ProviderModelMode.PICKED:
      return "picked";
    case ProviderModelMode.FREE:
      return "free";
    case ProviderModelMode.NONE:
      return "none";
    default:
      return "all";
  }
}

function modeProto(k: ModeKey): ProviderModelMode {
  switch (k) {
    case "picked":
      return ProviderModelMode.PICKED;
    case "free":
      return ProviderModelMode.FREE;
    case "none":
      return ProviderModelMode.NONE;
    default:
      return ProviderModelMode.ALL;
  }
}

// ProviderModels chooses how an endpoint exposes upstream models: All models
// (auto-sync), Picked only (chips + glob/regex patterns), Free only, or Usage
// only (none). Refreshing a saved provider persists the updated upstream list
// and modelwire metadata immediately on the Node and reports added/removed models.
export function ProviderModels({
  client,
  agents,
  ask,
  ready,
  saved,
  listed,
  listedMs,
  modelMeta,
  mode,
  chosen,
  patterns,
  onModeChange,
  onChange,
  onPatternsChange,
}: {
  client: Remote | undefined;
  agents: Agent[];
  ask: Ask;
  ready: boolean;
  saved: boolean;
  listed?: Listed;
  listedMs?: bigint;
  modelMeta?: Record<string, ProviderModelMeta>;
  mode: ProviderModelMode;
  chosen: Chosen;
  patterns: string[];
  onModeChange: (mode: ProviderModelMode) => void;
  onChange: (chosen: Chosen) => void;
  onPatternsChange: (patterns: string[]) => void;
}) {
  const [list, setList] = useState<ProviderModelList>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [diffNote, setDiffNote] = useState("");
  const [filter, setFilter] = useState("");
  const [typed, setTyped] = useState("");
  const [patternInput, setPatternInput] = useState("");
  const [patternError, setPatternError] = useState("");
  const [showAll, setShowAll] = useState(false);
  const [showUnpicked, setShowUnpicked] = useState(false);
  const autoFetched = useRef("");

  const able =
    client !== undefined &&
    ready &&
    ask.dialects.length > 0 &&
    (saved || ask.secret !== "" || ask.noKey);

  const canPersistRefresh = saved && ask.secret === "";

  const fetchModels = useCallback(async () => {
    if (!client || !able) return;
    setBusy(true);
    setError("");
    setDiffNote("");
    try {
      if (canPersistRefresh) {
        const res = await refreshProviderModels(client, ask.id);
        const first = res.results[0];
        if (first) {
          const errs = Object.values(first.errors);
          if (errs.length > 0) {
            setError(errs.join(" · "));
          }
          const parts: string[] = [t("providers.refreshCount", { n: first.count })];
          if (first.added.length > 0) {
            const head = first.added.slice(0, 3).join(", ");
            parts.push(
              first.added.length > 3
                ? t("providers.refreshAddedMore", {
                    models: head,
                    more: first.added.length - 3,
                  })
                : t("providers.refreshAdded", { models: head }),
            );
          }
          if (first.removed.length > 0) {
            parts.push(t("providers.refreshRemoved", { n: first.removed.length }));
          }
          if (first.added.length === 0 && first.removed.length === 0 && errs.length === 0) {
            parts.push(t("providers.refreshUnchanged"));
          }
          setDiffNote(parts.join(" · "));
        }
        setList(undefined);
      } else {
        setList(await listProviderModels(client, ask));
      }
    } catch (e) {
      setError(e instanceof Error ? e.message.replace(/^protocol: \w+: /, "") : String(e));
    } finally {
      setBusy(false);
    }
  }, [client, able, canPersistRefresh, ask]);

  const served = ask.dialects;
  const named = (d: string) => agentNames(agentsOf(d, agents)) || d;
  const fetched = useMemo(
    () =>
      list
        ? Object.fromEntries(Object.entries(list.listed).map(([d, m]) => [d, m.ids]))
        : undefined,
    [list],
  );
  // A failed dialect keeps its last saved list. A successful empty list clears it.
  const effectiveListed = useMemo(
    () =>
      fetched
        ? { ...(saved && !ask.secret ? listed : undefined), ...fetched }
        : saved
          ? listed
          : undefined,
    [fetched, saved, ask.secret, listed],
  );
  const effectiveMeta = useMemo<Record<string, ProviderModelMeta>>(
    () => (list ? list.meta : saved ? (modelMeta ?? {}) : {}),
    [list, saved, modelMeta],
  );
  const models = useMemo(
    () => listedModels(effectiveListed, chosen, served),
    [effectiveListed, chosen, served],
  );
  const listedIdSet = useMemo(() => {
    const set = new Set<string>();
    for (const d of served) {
      for (const id of effectiveListed?.[d] ?? []) set.add(id);
    }
    return set;
  }, [effectiveListed, served]);

  // Auto-fetch once when opening a saved provider that has no listed models yet.
  useEffect(() => {
    if (!canPersistRefresh || !able || busy) return;
    if (listedIdSet.size > 0 || (listedMs !== undefined && listedMs > 0n)) return;
    if (autoFetched.current === ask.id) return;
    autoFetched.current = ask.id;
    void fetchModels();
  }, [canPersistRefresh, able, busy, listedIdSet.size, listedMs, ask.id, fetchModels]);

  const allListedIds = useMemo(() => [...listedIdSet], [listedIdSet]);
  const freshIds = useMemo(
    () => (saved ? freshModelIds(ask.id, allListedIds) : new Set<string>()),
    [saved, ask.id, allListedIds],
  );
  const matchedByPattern = useMemo(
    () => patternMatchedIds(patterns, allListedIds, effectiveMeta),
    [patterns, allListedIds, effectiveMeta],
  );
  const hasFreeAndPaid = useMemo(() => {
    const freeCount = allListedIds.filter((id) => isFreeModel(id, effectiveMeta[id])).length;
    return mode === ProviderModelMode.FREE || (freeCount > 0 && freeCount < allListedIds.length);
  }, [allListedIds, effectiveMeta, mode]);

  const activeKey = modeKey(mode);
  const found = useMemo(() => matching(models, filter), [models, filter]);

  const pickedCount = useMemo(
    () => models.filter((m) => isModelPicked(chosen, m) || matchedByPattern.has(m.id)).length,
    [models, chosen, matchedByPattern],
  );
  const freeCount = useMemo(
    () => allListedIds.filter((id) => isFreeModel(id, effectiveMeta[id])).length,
    [allListedIds, effectiveMeta],
  );

  // Under Picked only (unfiltered), show picked + pattern-matched + New models first
  // so large relays stay scannable, with a "Show N more" button for the rest.
  const visibleModels = useMemo(() => {
    let items = found;
    if (activeKey === "free") {
      items = found.filter((m) => isFreeModel(m.id, effectiveMeta[m.id]));
    } else if (activeKey === "picked" && !filter && !showUnpicked && pickedCount > 0) {
      items = found.filter(
        (m) =>
          isModelPicked(chosen, m) ||
          matchedByPattern.has(m.id) ||
          freshIds.has(m.id) ||
          !listedIdSet.has(m.id),
      );
    }
    return showAll || filter ? items : items.slice(0, shownAtMost);
  }, [
    found,
    activeKey,
    effectiveMeta,
    filter,
    showUnpicked,
    pickedCount,
    chosen,
    matchedByPattern,
    freshIds,
    listedIdSet,
    showAll,
  ]);

  const totalEligible =
    activeKey === "free"
      ? found.filter((m) => isFreeModel(m.id, effectiveMeta[m.id])).length
      : found.length;
  const hiddenCount = Math.max(0, totalEligible - visibleModels.length);
  const groups = useMemo(
    () => groupModelsByMaker(visibleModels, effectiveMeta),
    [visibleModels, effectiveMeta],
  );

  const failures = [
    ...Object.entries(list?.errors ?? {}).map(([d, e]) =>
      t("providers.modelsFailed", { api: named(d), error: e }),
    ),
    error,
  ].filter(Boolean);

  const clickChip = (m: ListedModel) => {
    if (activeKey === "picked") {
      if (matchedByPattern.has(m.id) && !isModelPicked(chosen, m)) return;
      onChange(toggleModel(chosen, m));
      setShowUnpicked(true);
    } else {
      // Clicking a chip in Vendor's list / Free / None switches to Picked only with it selected.
      onModeChange(ProviderModelMode.PICKED);
      onChange(toggleModel({}, m, true));
      setShowUnpicked(true);
    }
    if (freshIds.has(m.id)) {
      markModelsSeen(ask.id, allListedIds);
    }
  };

  const addCustom = () => {
    const raw = typed.trim();
    if (!raw) return;
    if (activeKey !== "picked") onModeChange(ProviderModelMode.PICKED);
    onChange(addCustomModelIds(chosen, raw, served));
    setTyped("");
  };

  const addPattern = () => {
    const raw = patternInput.trim();
    if (!raw) return;
    const compiled = compileModelPattern(raw);
    if (!compiled.ok) {
      setPatternError(t("providers.invalidPattern"));
      return;
    }
    setPatternError("");
    if (activeKey !== "picked") onModeChange(ProviderModelMode.PICKED);
    if (!patterns.includes(raw)) {
      onPatternsChange([...patterns, raw]);
    }
    setPatternInput("");
  };

  const modeSummary = (() => {
    switch (activeKey) {
      case "all":
        return t("providers.modeAllHint", { n: allListedIds.length });
      case "picked":
        return t("providers.modePickedHint", { n: pickedCount, max: maxChosen });
      case "free":
        return t("providers.modeFreeHint", { n: freeCount });
      case "none":
        return t("providers.modeNoneHint");
    }
  })();

  const modeOptions: { key: ModeKey; label: string }[] = [
    { key: "all", label: t("providers.modeAll") },
    { key: "picked", label: t("providers.modePicked") },
    ...(hasFreeAndPaid ? [{ key: "free" as const, label: t("providers.modeFree") }] : []),
    { key: "none", label: t("providers.modeNone") },
  ];

  return (
    <AgentAppProjectSection
      title={t("providers.models")}
      description={<span className="tabular-nums">{modeSummary}</span>}
      action={
        <Button
          type="button"
          variant="ghost"
          size="sm"
          disabled={!able || busy}
          onClick={() => void fetchModels()}
        >
          {busy ? <Spinner /> : <HugeiconsIcon icon={RefreshIcon} strokeWidth={2} />}
          {t("providers.fetchModels")}
        </Button>
      }
    >
      <div className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <ToggleGroup
            size="sm"
            variant="outline"
            spacing={0}
            value={[activeKey]}
            onValueChange={(v: string[]) => {
              const next = v[0] as ModeKey | undefined;
              if (next) {
                onModeChange(modeProto(next));
                setShowUnpicked(false);
                setShowAll(false);
              }
            }}
          >
            {modeOptions.map((opt) => (
              <ToggleGroupItem key={opt.key} value={opt.key}>
                {opt.label}
              </ToggleGroupItem>
            ))}
          </ToggleGroup>
          {activeKey === "picked" && found.length > 1 && (
            <div className="flex items-center gap-2">
              <Button
                type="button"
                variant="ghost"
                size="sm"
                onClick={() => {
                  onChange(pickAllModels(chosen, found, true));
                  setShowUnpicked(true);
                }}
              >
                {t("providers.selectAll")}
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                onClick={() => {
                  onChange(pickAllModels(chosen, found, false));
                  onPatternsChange([]);
                }}
              >
                {t("providers.selectNone")}
              </Button>
            </div>
          )}
        </div>

        {diffNote && (
          <p role="status" className="text-muted-foreground text-xs">
            {diffNote}
          </p>
        )}
        {failures.map((f) => (
          <PrivateError key={f}>{f}</PrivateError>
        ))}

        {models.length > filterFrom && activeKey !== "none" && (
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

        {activeKey !== "none" && groups.length > 0 && (
          <div className="flex flex-col gap-3">
            {groups.map((group) => (
              <div key={group.maker} className="flex flex-col gap-2">
                {groups.length > 1 && (
                  <div className="font-medium text-muted-foreground text-xs">{group.label}</div>
                )}
                <div className="flex flex-wrap gap-2">
                  {group.items.map((m) => {
                    const meta = effectiveMeta[m.id];
                    const free = isFreeModel(m.id, meta);
                    const picked = isModelPicked(chosen, m);
                    const byPattern = activeKey === "picked" && matchedByPattern.has(m.id);
                    const active =
                      activeKey === "all" ||
                      (activeKey === "free" && free) ||
                      (activeKey === "picked" && (picked || byPattern));
                    const isNew = freshIds.has(m.id) && !picked && !byPattern;
                    const isCustom = !listedIdSet.has(m.id);
                    const cw = formatContextWindow(meta?.contextWindow);
                    const paidPrice = !free && meta?.price ? meta.price : "";
                    const spec = [cw, paidPrice].filter(Boolean).join(" · ");
                    return (
                      <Button
                        key={m.id}
                        type="button"
                        size="sm"
                        variant={active ? "secondary" : "outline"}
                        aria-pressed={active}
                        onClick={() => clickChip(m)}
                        className="h-auto gap-2 py-1 font-mono font-normal text-xs"
                      >
                        <span className="truncate">{m.id}</span>
                        {spec && (
                          <span className="font-sans text-muted-foreground text-xs tabular-nums">
                            {spec}
                          </span>
                        )}
                        {isNew && <Badge variant="default">{t("providers.modelNew")}</Badge>}
                        {free && <Badge variant="outline">{t("providers.modelFree")}</Badge>}
                        {meta?.thinking && (
                          <Badge variant="outline">{t("providers.modelThinking")}</Badge>
                        )}
                        {meta?.deprecated && (
                          <Badge variant="destructive">{t("providers.modelDeprecated")}</Badge>
                        )}
                        {byPattern && !picked && (
                          <Badge variant="outline">{t("providers.modelByPattern")}</Badge>
                        )}
                        {isCustom && <Badge variant="outline">{t("providers.modelCustom")}</Badge>}
                      </Button>
                    );
                  })}
                </div>
              </div>
            ))}
            {hiddenCount > 0 && (
              <div className="flex">
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  onClick={() => {
                    if (activeKey === "picked" && !showUnpicked) setShowUnpicked(true);
                    else setShowAll(true);
                  }}
                >
                  {t("providers.showMoreModels", { n: hiddenCount })}
                </Button>
              </div>
            )}
          </div>
        )}

        {activeKey === "picked" && (
          <div className="flex flex-col gap-2">
            <div className="font-medium text-muted-foreground text-xs">
              {t("providers.patternsTitle")}
            </div>
            {patterns.length > 0 && (
              <div className="flex flex-wrap gap-2">
                {patterns.map((pat) => {
                  const count = patternMatchedIds([pat], allListedIds, effectiveMeta).size;
                  return (
                    <div key={pat} className="flex items-center gap-1 rounded-md border px-2 py-1">
                      <span className="font-mono text-xs">{pat}</span>
                      <Badge variant="secondary">
                        {t("providers.patternMatches", { n: count })}
                      </Badge>
                      <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        onClick={() => onPatternsChange(patterns.filter((x) => x !== pat))}
                      >
                        {t("providers.removePattern")}
                      </Button>
                    </div>
                  );
                })}
              </div>
            )}
            <div className="flex items-center gap-2">
              <Input
                value={patternInput}
                placeholder={t("providers.patternPlaceholder")}
                aria-label={t("providers.patternsTitle")}
                autoComplete="off"
                spellCheck={false}
                onChange={(e) => {
                  setPatternInput(e.target.value);
                  setPatternError("");
                }}
                onKeyDown={(e) => {
                  if (e.key !== "Enter") return;
                  e.preventDefault();
                  addPattern();
                }}
              />
              <Button type="button" variant="outline" size="sm" onClick={addPattern}>
                <HugeiconsIcon icon={PlusSignIcon} strokeWidth={2} aria-hidden />
                {t("providers.addPattern")}
              </Button>
            </div>
            {patternError && <PrivateError>{patternError}</PrivateError>}
          </div>
        )}

        {activeKey !== "none" && (
          <div className="flex items-center gap-2">
            <Input
              value={typed}
              placeholder={t("providers.addModel")}
              aria-label={t("providers.addModel")}
              autoComplete="off"
              spellCheck={false}
              onChange={(e) => setTyped(e.target.value)}
              onKeyDown={(e) => {
                if (e.key !== "Enter") return;
                e.preventDefault();
                addCustom();
              }}
            />
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={!typed.trim()}
              onClick={addCustom}
            >
              {t("providers.addModelButton")}
            </Button>
          </div>
        )}
      </div>
    </AgentAppProjectSection>
  );
}
