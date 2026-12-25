import { ChartColumnIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import { type AppCommands, decodeHourUsage, type HourUsage, USAGE_HOURS } from "@vandra/app";
import { type ReactNode, useMemo, useState } from "react";
import { AgentAppHeader } from "@/components/agent-app/agent-app";
import { AgentAppPage, AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { SkeletonLines } from "@/components/skeleton-layouts";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Empty, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Progress, ProgressLabel, ProgressValue } from "@/components/ui/progress";
import { Skeleton } from "@/components/ui/skeleton";
import { useCollection, useCollections } from "../node/hooks.ts";
import { formatNumber, numberFormat } from "../shared/format.ts";
import { Masked, MaskedFolder, useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { Pending } from "../shared/Pending.tsx";
import { CacheRewrite } from "./CacheRewrite.tsx";
import type { ExitCache } from "./cacheRate.ts";
import { DayChart } from "./DayChart.tsx";
import { modelLabel } from "./modelLabel.ts";
import { PriceReferences } from "./PriceReferences.tsx";
import { PriceSource, pricesLine, usePrices } from "./PriceSource.tsx";
import { Stats } from "./Stats.tsx";
import { whyText } from "./unpriced.ts";
import {
  by,
  byDay,
  byProject,
  compact,
  dayOf,
  daysBack,
  money,
  names,
  type Spent,
  since,
  tokens,
} from "./usage.ts";
import { useExitCache } from "./useExitCache.ts";

const change = numberFormat({
  style: "percent",
  maximumFractionDigits: 0,
  signDisplay: "exceptZero",
});

// A long breakdown shows this many rows until asked for the rest.
const shown = 8;

// UsagePage is what one Node's agents' models used and cost, over the
// last days.
export function UsagePage({
  client,
  commands,
  loose,
}: {
  client: Remote;
  commands: AppCommands;
  // loose are the directories of conversations in no project: the Node's
  // own for one, and the home directory.
  loose: Set<string>;
}) {
  const masked = useMasking();
  const prices = usePrices(client);
  const rows = useCollection(client, USAGE_HOURS);
  const hours = useMemo(() => rows?.map((r) => decodeHourUsage(r.data)), [rows]);
  // Fixed while the page is open, so its sums stay put.
  const [now] = useState(() => Date.now());
  const exits = useExitCache(useMemo(() => [client], [client]));
  return (
    <UsageBody
      title={t("usage.title")}
      sources={[{ key: "", name: "", hours, loose }]}
      exits={exits}
      now={now}
      actions={
        <>
          <PriceReferences client={client} prices={prices} />
          <PriceSource prices={prices} commands={commands} />
        </>
      }
      alert={
        prices?.error && (
          <Alert variant="destructive">
            <AlertDescription>{masked ? "***" : pricesLine(prices, now)}</AlertDescription>
          </Alert>
        )
      }
    />
  );
}

// AllUsagePage is the same of every Node at once, and what each spent.
export function AllUsagePage({
  nodes,
  loose,
}: {
  nodes: { key: string; name: string; client: Remote }[];
  // loose are each Node's directories of conversations in no project.
  loose: (key: string) => Set<string>;
}) {
  const rows = useCollections(
    nodes.map((n) => n.client),
    USAGE_HOURS,
  );
  const [now] = useState(() => Date.now());
  const sources = nodes.map((n, i) => ({
    key: n.key,
    name: n.name,
    hours: rows[i]?.map((r) => decodeHourUsage(r.data)),
    loose: loose(n.key),
  }));
  const exits = useExitCache(nodes.map((n) => n.client));
  return <UsageBody title={t("usage.allTitle")} sources={sources} exits={exits} now={now} />;
}

interface Source {
  key: string;
  name: string;
  // hours are undefined until the Node has told them.
  hours: HourUsage[] | undefined;
  loose: Set<string>;
}

function UsageBody({
  title,
  sources,
  exits,
  now,
  actions,
  alert,
}: {
  title: string;
  sources: Source[];
  exits: ExitCache[];
  now: number;
  actions?: ReactNode;
  alert?: ReactNode;
}) {
  const told = sources.some((s) => s.hours !== undefined);
  const hours = sources.flatMap((s) => s.hours ?? []);
  const month = daysBack(now, 29);
  const week = since(hours, daysBack(now, 6));
  const weekBefore = since(hours, daysBack(now, 13)).cost - week.cost;
  const vsWeek =
    weekBefore > 0 ? t("usage.vsWeek", { change: change(week.cost / weekBefore - 1) }) : undefined;
  const periods: [string, Spent, string | undefined][] = [
    [t("usage.today"), since(hours, dayOf(now)), undefined],
    [t("usage.week"), week, vsWeek],
    [t("usage.month"), since(hours, month), undefined],
  ];
  const models = by(hours, month, (h) => h.usage?.model ?? "");
  // Each Node's projects named among its own; with more than one Node,
  // each named with its Node too.
  const many = sources.length > 1;
  const projects = sources
    .flatMap((source) => {
      const own = byProject(source.hours ?? [], month, source.loose);
      const projectNames = names(own.map((p) => p.key).filter(Boolean));
      return own.map((p) => {
        const label = projectNames.get(p.key) ?? t("draft.none");
        return {
          key: `${source.key}:${p.key}`,
          label: (
            <>
              <MaskedFolder name={label} path={p.key} />
              {many && (
                <>
                  {" · "}
                  <Masked value={source.name} />
                </>
              )}
            </>
          ),
          title: p.key,
          spent: p.spent,
        };
      });
    })
    .sort((a, b) => b.spent.cost - a.spent.cost || tokens(b.spent) - tokens(a.spent));
  const perNode = sources
    .map((source) => ({
      key: source.key,
      label: <Masked value={source.name} />,
      spent: since(source.hours ?? [], month),
    }))
    .filter((n) => n.spent.requests > 0)
    .sort((a, b) => b.spent.cost - a.spent.cost || tokens(b.spent) - tokens(a.spent));
  const lastMonth = periods[2]?.[1];

  return (
    <>
      <AgentAppHeader />
      <AgentAppPage title={title} actions={actions}>
        {alert}
        {!told ? (
          <Pending>
            <Stats
              stats={periods.map(([label]) => ({
                label,
                value: <Skeleton className="h-6 w-20" />,
                detail: <SkeletonLines widths={["w-28"]} />,
              }))}
            />
          </Pending>
        ) : hours.length === 0 ? (
          <Empty>
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <HugeiconsIcon icon={ChartColumnIcon} strokeWidth={2} />
              </EmptyMedia>
              <EmptyTitle>{t("usage.none")}</EmptyTitle>
            </EmptyHeader>
          </Empty>
        ) : (
          <div className="flex flex-col gap-8">
            <div className="flex flex-col gap-4">
              <Stats
                stats={periods.map(([label, s, note]) => ({
                  label,
                  value: money(s.cost),
                  detail: (
                    <>
                      {t("usage.tokensRequests", {
                        tokens: compact(tokens(s)),
                        requests: formatNumber(s.requests),
                      })}
                      {s.estimated > 0 && (
                        <span className="block">
                          {t("usage.estimatedPart", { amount: money(s.estimated) })}
                        </span>
                      )}
                      {note && <span className="block">{note}</span>}
                    </>
                  ),
                }))}
              />
              {lastMonth && lastMonth.unpriced > 0 && (
                <p className="text-muted-foreground text-sm">
                  {t("usage.unpriced", {
                    n: formatNumber(lastMonth.unpriced),
                    why: whyText(lastMonth.why),
                  })}
                </p>
              )}
            </div>
            <AgentAppProjectSection title={t("usage.perDay")}>
              <DayChart days={byDay(hours, now, 30)} />
            </AgentAppProjectSection>
            <div className="@container">
              <div className="grid gap-8 @lg:grid-cols-2">
                {many && <Ranked title={t("usage.byNode")} rows={perNode} />}
                <Ranked title={t("usage.byProject")} rows={projects} folded />
                {exits.length > 0 && <ByExit exits={exits} />}
                <Ranked
                  title={t("usage.byModel")}
                  rows={models.map((m) => ({
                    key: m.key,
                    label: modelLabel(m.key),
                    spent: m.spent,
                  }))}
                />
              </div>
            </div>
          </div>
        )}
      </AgentAppPage>
    </>
  );
}

// ByExit is each borrowed Exit's cache rewrite rate in the last hour and
// day: a rate that grows is an Exit making its runs anew.
function ByExit({ exits }: { exits: ExitCache[] }) {
  return (
    <AgentAppProjectSection title={t("usage.byExit")} className="min-w-0">
      <ul className="flex flex-col gap-3">
        {exits.map((e) => (
          <li
            key={e.id}
            className="flex items-baseline justify-between gap-4 text-sm"
            title={t("usage.tokensRequests", {
              tokens: compact(e.day.read + e.day.write),
              requests: formatNumber(e.day.requests),
            })}
          >
            <span className="min-w-0 truncate">
              <Masked value={e.name} />
            </span>
            <span className="shrink-0 text-muted-foreground tabular-nums">
              <CacheRewrite hour={e.hour} day={e.day} />
            </span>
          </li>
        ))}
      </ul>
    </AgentAppProjectSection>
  );
}

// Ranked is spending by something, the costliest first, each with a bar
// as long as its share of the costliest; its tokens are a hover away.
function Ranked({
  title,
  rows,
  folded = false,
}: {
  title: string;
  rows: { key: string; label: ReactNode; title?: string; spent: Spent }[];
  // folded shows the first rows only, until asked for the rest.
  folded?: boolean;
}) {
  const masked = useMasking();
  const [all, setAll] = useState(false);
  const visible = folded && !all ? rows.slice(0, shown) : rows;
  const top = Math.max(0, ...rows.map((r) => r.spent.cost));
  return (
    <AgentAppProjectSection title={title} className="min-w-0">
      <ul className="flex flex-col gap-3">
        {visible.map((r) => (
          <li
            key={r.key}
            title={[
              masked ? undefined : r.title,
              t("usage.tokenParts", {
                input: compact(r.spent.input),
                cacheRead: compact(r.spent.cacheRead),
                cacheWrite: compact(r.spent.cacheWrite),
                output: compact(r.spent.output),
              }),
              t("usage.tokensRequests", {
                tokens: compact(tokens(r.spent)),
                requests: formatNumber(r.spent.requests),
              }),
            ]
              .filter(Boolean)
              .join("\n")}
          >
            <Progress value={top > 0 ? (r.spent.cost / top) * 100 : 0}>
              <ProgressLabel className="min-w-0 truncate">{r.label}</ProgressLabel>
              <ProgressValue>
                {() =>
                  [
                    money(r.spent.cost),
                    r.spent.estimated > 0
                      ? t("usage.estimatedPart", { amount: money(r.spent.estimated) })
                      : "",
                    r.spent.unpriced > 0
                      ? t("usage.unpricedCount", {
                          n: formatNumber(r.spent.unpriced),
                          why: whyText(r.spent.why),
                        })
                      : "",
                  ]
                    .filter(Boolean)
                    .join(" · ")
                }
              </ProgressValue>
            </Progress>
          </li>
        ))}
      </ul>
      {visible.length < rows.length && (
        <Button variant="ghost" size="sm" className="self-start" onClick={() => setAll(true)}>
          {t("usage.showAll", { n: formatNumber(rows.length) })}
        </Button>
      )}
    </AgentAppProjectSection>
  );
}
