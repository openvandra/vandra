import type { Remote } from "@bowl42/keywire/state";
import { ChartColumnIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { type AppCommands, decodeHourUsage, type HourUsage, USAGE_HOURS } from "@vandra/app";
import { type ReactNode, useMemo, useState } from "react";
import { AgentAppHeader } from "@/components/agent-app/agent-app";
import { AgentAppPage, AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Empty, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Progress, ProgressLabel, ProgressValue } from "@/components/ui/progress";
import { Skeleton } from "@/components/ui/skeleton";
import { useCollection, useCollections } from "../node/hooks.ts";
import { t } from "../shared/messages.ts";
import { Pending } from "../shared/Pending.tsx";
import { SkeletonLine } from "../shared/Skeletons.tsx";
import { DayChart } from "./DayChart.tsx";
import { modelLabel } from "./modelLabel.ts";
import { PriceSource, pricesLine, usePrices } from "./PriceSource.tsx";
import { Stats } from "./Stats.tsx";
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

const whole = new Intl.NumberFormat();
const change = new Intl.NumberFormat(undefined, {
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
  const prices = usePrices(client);
  const rows = useCollection(client, USAGE_HOURS);
  const hours = useMemo(() => rows?.map((r) => decodeHourUsage(r.data)), [rows]);
  // Fixed while the page is open, so its sums stay put.
  const [now] = useState(() => Date.now());
  return (
    <UsageBody
      title={t("usage.title")}
      sources={[{ key: "", name: "", hours, loose }]}
      now={now}
      actions={<PriceSource prices={prices} commands={commands} />}
      alert={
        prices?.error && (
          <Alert variant="destructive">
            <AlertDescription>{pricesLine(prices, now)}</AlertDescription>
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
  return <UsageBody title={t("usage.allTitle")} sources={sources} now={now} />;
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
  now,
  actions,
  alert,
}: {
  title: string;
  sources: Source[];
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
    weekBefore > 0
      ? t("usage.vsWeek", { change: change.format(week.cost / weekBefore - 1) })
      : undefined;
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
          label: many ? t("usage.onNode", { project: label, node: source.name }) : label,
          title: p.key,
          spent: p.spent,
        };
      });
    })
    .sort((a, b) => b.spent.cost - a.spent.cost || tokens(b.spent) - tokens(a.spent));
  const perNode = sources
    .map((source) => ({
      key: source.key,
      label: source.name,
      spent: since(source.hours ?? [], month),
    }))
    .filter((n) => n.spent.requests > 0)
    .sort((a, b) => b.spent.cost - a.spent.cost || tokens(b.spent) - tokens(a.spent));
  const unpriced = periods[2]?.[1].unpriced ?? 0;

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
                detail: <SkeletonLine className="w-28" />,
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
                        requests: whole.format(s.requests),
                      })}
                      {note && <span className="block">{note}</span>}
                    </>
                  ),
                }))}
              />
              {unpriced > 0 && (
                <p className="text-muted-foreground text-sm">
                  {t("usage.unpriced", { n: whole.format(unpriced) })}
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

// Ranked is spending by something, the costliest first, each with a bar
// as long as its share of the costliest; its tokens are a hover away.
function Ranked({
  title,
  rows,
  folded = false,
}: {
  title: string;
  rows: { key: string; label: string; title?: string; spent: Spent }[];
  // folded shows the first rows only, until asked for the rest.
  folded?: boolean;
}) {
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
              r.title,
              t("usage.tokenParts", {
                input: compact(r.spent.input),
                cacheRead: compact(r.spent.cacheRead),
                cacheWrite: compact(r.spent.cacheWrite),
                output: compact(r.spent.output),
              }),
              t("usage.tokensRequests", {
                tokens: compact(tokens(r.spent)),
                requests: whole.format(r.spent.requests),
              }),
            ]
              .filter(Boolean)
              .join("\n")}
          >
            <Progress value={top > 0 ? (r.spent.cost / top) * 100 : 0}>
              <ProgressLabel className="min-w-0 truncate">{r.label}</ProgressLabel>
              <ProgressValue>{() => money(r.spent.cost)}</ProgressValue>
            </Progress>
          </li>
        ))}
      </ul>
      {visible.length < rows.length && (
        <Button variant="ghost" size="sm" className="self-start" onClick={() => setAll(true)}>
          {t("usage.showAll", { n: whole.format(rows.length) })}
        </Button>
      )}
    </AgentAppProjectSection>
  );
}
