import type { HourUsage, Prices } from "@vandra/app";
import {
  AgentAppPage,
  AgentAppProjectSection,
  Button,
  ChartAxis,
  ChartBar,
  ChartContainer,
  ChartGrid,
  ChartPlot,
  MessageError,
  Progress,
  ProgressLabel,
  Stat,
  StatDetail,
  StatGrid,
  StatLabel,
  StatValue,
  Text,
} from "agentui/native";
import { computed, signal, View } from "nsh";
import { modelLabel } from "../../../web/src/sessions/modelLabel.ts";
import { t } from "./messages.ts";
import { PriceSource } from "./PriceSource.tsx";
import { axisMoney, money, type Spent, summarizeUsage, tokens } from "./usage.ts";

export type UsageSource = { key: string; name: string; hours?: HourUsage[]; loose: Set<string> };

const percentChange = new Intl.NumberFormat("en", {
  style: "percent",
  maximumFractionDigits: 0,
  signDisplay: "exceptZero",
});

export function UsagePage(props: {
  sources: UsageSource[];
  now: number;
  prices?: Prices;
  status?: "idle" | "loading" | "ready" | "error";
  syncing?: boolean;
  error?: string;
  failedCount?: number;
  onRetry?: () => void;
  onPriceSourceChange?: (source: string) => Promise<void>;
}) {
  const summary = computed(() => summarizeUsage(props.sources, props.now));
  const effectiveStatus = computed(() => {
    if (props.status && props.status !== "idle") return props.status;
    return summary().hasHours ? "ready" : "loading";
  });
  const periods = computed(() => {
    const s = summary();
    return [
      { label: t("usage.today"), spent: s.today },
      { label: t("usage.week"), spent: s.week },
      { label: t("usage.month"), spent: s.month },
    ];
  });
  const weekChange = computed(() => {
    const s = summary();
    return s.prevWeekCost > 0 ? percentChange.format(s.week.cost / s.prevWeekCost - 1) : undefined;
  });
  const models = computed(() =>
    summary().models.map((row) => ({
      ...row,
      label: row.key ? modelLabel(row.key) : t("usage.unknown"),
    })),
  );
  const projects = computed(() => {
    const s = summary();
    const multi = s.sourceCount > 1;
    return s.projects.map((row) => ({
      key: row.key,
      spent: row.spent,
      label: `${row.hasProject ? row.label : t("usage.noProject")}${multi ? ` · ${row.sourceName}` : ""}`,
    }));
  });
  const nodes = computed(() => summary().nodes);
  const days = computed(() => summary().days);
  const chartTop = computed(() => summary().chartTop);
  const yTicks = computed(() => {
    const top = chartTop();
    return [0, top / 2, top];
  });
  const formatY = computed(() => axisMoney(chartTop()));
  const unpricedCount = computed(() => summary().month.unpriced);

  return (
    <AgentAppPage
      title={t("usage.title")}
      actions={
        <If when={props.onPriceSourceChange}>
          <PriceSource
            prices={props.prices}
            onChange={(source) => props.onPriceSourceChange!(source)}
          />
        </If>
      }
    >
      <If
        when={effectiveStatus() !== "error" || summary().hasHours}
        else={
          <View class="gap-3">
            <MessageError
              title={t("usage.failed")}
              description={props.error || t("usage.failedDetail")}
            />
            <If when={props.onRetry}>
              <View class="flex-row">
                <Button
                  testID="usage-retry"
                  variant="outline"
                  size="sm"
                  onPress={() => props.onRetry!()}
                >
                  {t("usage.retry")}
                </Button>
              </View>
            </If>
          </View>
        }
      >
        <If when={summary().hasHours} else={<Text tone="muted">{t("usage.loading")}</Text>}>
          <If when={props.error}>
            <View class="gap-2">
              <MessageError title={t("usage.failed")} description={props.error!} />
              <If when={props.onRetry}>
                <View class="flex-row">
                  <Button
                    testID="usage-retry"
                    variant="outline"
                    size="sm"
                    onPress={() => props.onRetry!()}
                  >
                    {t("usage.retry")}
                  </Button>
                </View>
              </If>
            </View>
          </If>
          <If when={props.syncing}>
            <Text size="sm" tone="muted">
              {t("usage.syncing")}
            </Text>
          </If>
          <If when={(props.failedCount ?? 0) > 0}>
            <View class="flex-row items-center gap-2">
              <Text
                size="sm"
                tone="muted"
              >{`${props.failedCount} ${t("usage.partialFailed")}`}</Text>
              <If when={props.onRetry}>
                <Button
                  testID="usage-retry-partial"
                  variant="ghost"
                  size="sm"
                  onPress={() => props.onRetry!()}
                >
                  {t("usage.retry")}
                </Button>
              </If>
            </View>
          </If>
          <If when={summary().totalCount > 0} else={<Text tone="muted">{t("usage.none")}</Text>}>
            <View class="gap-4">
              <StatGrid>
                <Each of={periods()} key={(period) => period.label}>
                  {(period) => (
                    <Stat>
                      <StatLabel>{period().label}</StatLabel>
                      <StatValue>{money(period().spent.cost)}</StatValue>
                      <StatDetail>{`${tokens(period().spent).toLocaleString()} ${t("usage.tokens")}, ${period().spent.requests.toLocaleString()} ${t("usage.requests")}`}</StatDetail>
                      <If when={period().label === t("usage.week") && weekChange()}>
                        <StatDetail>{`${weekChange()} ${t("usage.vsWeek")}`}</StatDetail>
                      </If>
                    </Stat>
                  )}
                </Each>
              </StatGrid>
              <If when={unpricedCount() > 0}>
                <Text
                  size="sm"
                  tone="muted"
                >{`${unpricedCount()} ${t("usage.unpricedCount")}`}</Text>
              </If>
            </View>
            <AgentAppProjectSection title={t("usage.perDay")}>
              <ChartContainer
                class="aspect-auto flex-col"
                accessibilityLabel={t("usage.perDay")}
                config={[
                  { key: "cost", label: t("usage.cost"), color: "primary" },
                  { key: "today", label: t("usage.today"), color: "primary" },
                  { key: "earlier", label: t("usage.perDay"), color: "muted-foreground" },
                ]}
              >
                <ChartPlot
                  data={days()}
                  xScale={{ type: "band" }}
                  yScale={{ type: "linear", domain: [0, chartTop()] }}
                  class="h-72 mb-6 ml-12"
                  accessibilityLabel={t("usage.perDay")}
                >
                  <ChartGrid y={yTicks()} />
                  <ChartBar dataKey="cost" color={(day) => (day.isToday ? "today" : "earlier")} />
                  <ChartAxis
                    placement="bottom"
                    tickValues={[0, 7, 14, 21, 28]}
                    format={(value) =>
                      new Date(days()[Math.round(value)]!.day).toLocaleDateString("en", {
                        month: "short",
                        day: "numeric",
                      })
                    }
                  />
                  <ChartAxis placement="left" tickValues={yTicks()} format={formatY()} />
                </ChartPlot>
              </ChartContainer>
            </AgentAppProjectSection>
            <View class="flex-row flex-wrap gap-8">
              <If when={summary().sourceCount > 1}>
                <Ranked title={t("usage.byNode")} rows={nodes()} />
              </If>
              <Ranked title={t("usage.byProject")} rows={projects()} />
              <Ranked title={t("usage.byModel")} rows={models()} />
            </View>
          </If>
        </If>
      </If>
    </AgentAppPage>
  );
}

function Ranked(props: { title: string; rows: { key: string; label: string; spent: Spent }[] }) {
  const top = computed(() => Math.max(0, ...props.rows.map((row) => row.spent.cost)));
  const all = signal(false);
  const visible = computed(() => (all() ? props.rows : props.rows.slice(0, 8)));
  return (
    <View class="min-w-64 flex-1">
      <AgentAppProjectSection title={props.title}>
        <View class="gap-3">
          <Each of={visible()} key={(row) => row.key}>
            {(row) => (
              <Progress value={top() ? (100 * row().spent.cost) / top() : 0}>
                <ProgressLabel text={row().label} />
                <Text>{money(row().spent.cost)}</Text>
              </Progress>
            )}
          </Each>
          <If when={!all() && props.rows.length > 8}>
            <Button variant="ghost" size="sm" onPress={() => all.set(true)}>
              {t("usage.showAll")}
            </Button>
          </If>
        </View>
      </AgentAppProjectSection>
    </View>
  );
}
