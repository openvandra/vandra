import {
  ArrowLeft01Icon,
  ArrowRight01Icon,
  ChartColumnIcon,
  ChartUpIcon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import { modelCallsCollection } from "@vandra/app";
import { useMemo, useState } from "react";
import { Bar, BarChart, CartesianGrid, ReferenceLine, XAxis, YAxis } from "recharts";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import type { BrowserPage } from "@/components/browser";
import { SkeletonLines } from "@/components/skeleton-layouts";
import { Button } from "@/components/ui/button";
import { ButtonGroup, ButtonGroupText } from "@/components/ui/button-group";
import {
  type ChartConfig,
  ChartContainer,
  ChartLegend,
  ChartLegendContent,
  ChartTooltip,
  ChartTooltipContent,
} from "@/components/ui/chart";
import { Empty, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Skeleton } from "@/components/ui/skeleton";
import { useCollection } from "../node/hooks.ts";
import { dateTimeFormat, formatNumber, numberFormat } from "../shared/format.ts";
import { t } from "../shared/messages.ts";
import { Pending } from "../shared/Pending.tsx";
import { useMessages } from "../shared/useMessages.ts";
import { ceiling } from "./DayChart.tsx";
import { type Call, cacheShare, callsOf, peak } from "./modelCalls.ts";
import { modelLabel } from "./modelLabel.ts";
import { Stats } from "./Stats.tsx";
import { reasonText, unpricedOf, whyText } from "./unpriced.ts";
import { compact, money, percent } from "./usage.ts";

const signed = numberFormat({
  notation: "compact",
  maximumFractionDigits: 1,
  signDisplay: "exceptZero",
});
const clock = dateTimeFormat({ timeStyle: "medium" });
const dated = dateTimeFormat({ dateStyle: "medium", timeStyle: "short" });

// usagePage is the panel's page of what a conversation's requests to its
// model used.
export function usagePage(client: Remote, session: string, title: string): BrowserPage {
  return {
    id: `usage:${session}`,
    title,
    icon: <HugeiconsIcon icon={ChartUpIcon} strokeWidth={2} />,
    content: { type: "custom", element: <ConversationUsage client={client} session={session} /> },
  };
}

// ConversationUsage is what a conversation's requests used: its totals,
// how its context grew request by request, and each request, one at a
// time.
function ConversationUsage({ client, session }: { client: Remote; session: string }) {
  useMessages();
  const rows = useCollection(client, modelCallsCollection(session));
  const { sum, calls } = useMemo(() => callsOf(rows ?? []), [rows]);
  // The request shown: the latest, until the reader picks another.
  const [picked, setPicked] = useState<number>();
  const shown = calls.find((c) => c.n === picked) ?? calls.at(-1);
  return (
    <div className="@container min-h-0 flex-1 overflow-auto">
      <div className="mx-auto flex w-full max-w-column flex-col gap-8 px-4 py-8">
        {rows === undefined ? (
          <Pending>
            <Stats
              stats={[t("usage.tokens"), t("usage.cost")].map((label) => ({
                label,
                value: <Skeleton className="h-6 w-20" />,
                detail: <SkeletonLines widths={["w-28"]} />,
              }))}
            />
          </Pending>
        ) : !sum || calls.length === 0 ? (
          <Empty>
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <HugeiconsIcon icon={ChartColumnIcon} strokeWidth={2} />
              </EmptyMedia>
              <EmptyTitle>{t("usage.noRequests")}</EmptyTitle>
            </EmptyHeader>
          </Empty>
        ) : (
          <>
            <Totals sum={sum} />
            <ContextChart calls={calls} shown={shown} onPick={setPicked} />
            {shown && (
              <Request
                call={shown}
                count={Number(sum.usage?.requests ?? 0n)}
                calls={calls}
                onPick={setPicked}
              />
            )}
          </>
        )}
      </div>
    </div>
  );
}

function Totals({ sum }: { sum: NonNullable<ReturnType<typeof callsOf>["sum"]> }) {
  const u = sum.usage;
  const prompt = Number((u?.input ?? 0n) + (u?.cacheRead ?? 0n) + (u?.cacheWrite ?? 0n));
  const output = Number(u?.output ?? 0n);
  const unpriced = Number(u?.unpriced ?? 0n);
  const estimated = u?.estimated ?? 0;
  const costNotes = [
    ...(estimated > 0 ? [t("usage.estimatedPart", { amount: money(estimated) })] : []),
    ...(unpriced > 0
      ? [
          t("usage.unpricedCount", {
            n: formatNumber(unpriced),
            why: whyText(unpricedOf(u?.unpriced ?? 0n, u?.why)),
          }),
        ]
      : []),
  ];
  const hits = cacheShare(sum);
  return (
    <Stats
      stats={[
        {
          label: t("usage.tokens"),
          value: compact(prompt + output),
          detail: t("usage.inOut", { input: compact(prompt), output: compact(output) }),
        },
        {
          label: t("usage.cost"),
          value: money(u?.cost ?? 0),
          ...(costNotes.length > 0 && {
            detail: costNotes.map((n) => (
              <span key={n} className="block">
                {n}
              </span>
            )),
          }),
        },
        {
          label: t("usage.requests"),
          value: formatNumber(u?.requests ?? 0n),
          ...(u?.models.length && { detail: u.models.map(modelLabel).join(", ") }),
        },
        {
          label: t("usage.cacheHits"),
          value: hits === undefined ? "–" : percent(hits),
          ...(sum.saved > 0 && { detail: t("usage.saved", { amount: money(sum.saved) }) }),
        },
      ]}
    />
  );
}

// ContextChart is each request's context, in what it was made of, and its
// output over it; the request shown stands out, and a bar picked shows its
// request.
function ContextChart({
  calls,
  shown,
  onPick,
}: {
  calls: Call[];
  shown: Call | undefined;
  onPick: (n: number) => void;
}) {
  const config = {
    cacheRead: { label: t("usage.cacheRead"), color: "var(--chart-1)" },
    input: { label: t("usage.input"), color: "var(--chart-2)" },
    cacheWrite: { label: t("usage.cacheWrite"), color: "var(--chart-3)" },
    output: { label: t("usage.output"), color: "var(--chart-4)" },
  } satisfies ChartConfig;
  const parts = Object.keys(config) as (keyof typeof config)[];
  const top = ceiling(Math.max(...calls.map((c) => c.context + c.output)));
  const latest = calls.at(-1);
  const window = latest?.window ?? 0;
  return (
    <AgentAppProjectSection
      title={t("usage.contextGrowth")}
      action={
        <span className="text-muted-foreground text-sm tabular-nums">
          {t("usage.peakNow", {
            peak: compact(peak(calls)),
            now:
              window > 0
                ? t("usage.of", { used: compact(latest?.context ?? 0), window: compact(window) })
                : compact(latest?.context ?? 0),
          })}
        </span>
      }
    >
      <ChartContainer
        config={config}
        className="aspect-auto h-64 w-full"
        role="img"
        aria-label={t("usage.contextGrowth")}
      >
        <BarChart
          accessibilityLayer
          data={calls}
          margin={{ top: 8, left: 0, right: 0 }}
          barCategoryGap="10%"
          onClick={(state) => {
            const n = Number(state?.activeLabel);
            if (calls.some((c) => c.n === n)) onPick(n);
          }}
        >
          <CartesianGrid vertical={false} />
          <XAxis
            dataKey="n"
            tickLine={false}
            axisLine={false}
            tickMargin={8}
            minTickGap={24}
            tickFormatter={formatNumber}
          />
          <YAxis
            width="auto"
            domain={[0, top]}
            ticks={[0, top / 2, top]}
            tickLine={false}
            axisLine={false}
            tickFormatter={compact}
          />
          <ChartTooltip
            content={
              <ChartTooltipContent
                labelFormatter={(_, payload) => {
                  const c = payload[0]?.payload as Call | undefined;
                  return c
                    ? t("usage.requestLabel", { n: formatNumber(c.n), when: time(c.at) })
                    : "";
                }}
                formatter={(value, name) => (
                  <>
                    <span className="text-muted-foreground">
                      {config[name as keyof typeof config]?.label}
                    </span>
                    <span className="ms-auto font-medium font-mono text-foreground tabular-nums">
                      {formatNumber(value as number)}
                    </span>
                  </>
                )}
              />
            }
          />
          <ChartLegend content={<ChartLegendContent />} />
          {parts.map((key) => (
            <Bar key={key} dataKey={key} stackId="context" fill={`var(--color-${key})`} />
          ))}
          {shown && <ReferenceLine x={shown.n} stroke="var(--foreground)" strokeDasharray="4 4" />}
        </BarChart>
      </ChartContainer>
    </AgentAppProjectSection>
  );
}

// time words when a request was: its time today, its day and time before.
function time(at: number): string {
  if (at <= 0) return "–";
  const d = new Date(at);
  return d.toDateString() === new Date().toDateString() ? clock(d) : dated(d);
}

// Request is one request: which of them it is, with buttons to the one
// before and after, and what it used.
function Request({
  call,
  count,
  calls,
  onPick,
}: {
  call: Call;
  count: number;
  calls: Call[];
  onPick: (n: number) => void;
}) {
  const at = calls.indexOf(call);
  const before = calls[at - 1];
  const after = calls[at + 1];
  const share = call.context > 0 ? call.cacheRead / call.context : undefined;
  const rows: [string, string][] = [
    [t("usage.when"), time(call.at)],
    [t("usage.model"), call.model ? modelLabel(call.model) : "–"],
    [
      t("usage.cost"),
      call.cost === undefined
        ? reasonText(call.unpriced)
        : call.estimated
          ? t("usage.estimatedCost", { amount: money(call.cost) })
          : money(call.cost),
    ],
    [t("usage.cacheHits"), share === undefined ? "–" : percent(share)],
    [
      t("usage.context"),
      call.change === undefined
        ? formatNumber(call.context)
        : t("usage.contextChange", {
            context: formatNumber(call.context),
            change: signed(call.change),
          }),
    ],
    [t("usage.output"), formatNumber(call.output)],
  ];
  return (
    <AgentAppProjectSection
      title={t("usage.request")}
      action={
        <ButtonGroup>
          <Button
            variant="outline"
            size="icon"
            aria-label={t("usage.previousRequest")}
            disabled={!before}
            onClick={() => before && onPick(before.n)}
          >
            <HugeiconsIcon icon={ArrowLeft01Icon} strokeWidth={2} />
          </Button>
          <ButtonGroupText className="tabular-nums">
            {t("usage.requestOf", { n: formatNumber(call.n), count: formatNumber(count) })}
          </ButtonGroupText>
          <Button
            variant="outline"
            size="icon"
            aria-label={t("usage.nextRequest")}
            disabled={!after}
            onClick={() => after && onPick(after.n)}
          >
            <HugeiconsIcon icon={ArrowRight01Icon} strokeWidth={2} />
          </Button>
        </ButtonGroup>
      }
    >
      <dl className="grid grid-cols-2 gap-x-4 gap-y-2 text-sm @md:grid-cols-3">
        {rows.map(([label, value]) => (
          <div key={label} className="flex min-w-0 flex-col">
            <dt className="text-muted-foreground">{label}</dt>
            <dd className="truncate tabular-nums">{value}</dd>
          </div>
        ))}
      </dl>
    </AgentAppProjectSection>
  );
}
