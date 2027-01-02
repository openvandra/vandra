import { LimitStatus, type LimitWindow, type ProviderLimits } from "@vandra/app";
import { Text, UsageMeterGraphic, UsageMeterList } from "agentui/native";
import { cleanup, signal, View } from "nsh";
import {
  displayableWindow,
  limitFreshness,
  limitPercent,
  limitReset,
  limitResetDetail,
  limitSummary,
  partitionGroupWindows,
  staleAfterMs,
  windowGroups,
  windowReached,
} from "../shared/planLimits.ts";
import { sharedText } from "./messages.ts";

const COUNTDOWN_TICK_MS = 30_000;

function statusText(window: LimitWindow): string {
  return windowReached(window)
    ? sharedText("limits.reached")
    : window.status === LimitStatus.WARNING
      ? sharedText("limits.warning")
      : "";
}

function meterTone(window: LimitWindow): "default" | "warning" | "destructive" {
  return windowReached(window)
    ? "destructive"
    : window.status === LimitStatus.WARNING
      ? "warning"
      : "default";
}

function textTone(window: LimitWindow): "muted" | "warning" | "destructive" | undefined {
  const tone = meterTone(window);
  return tone === "default" ? "muted" : tone;
}

export function compactLimitText(window: LimitWindow): string {
  if (window.usedFraction !== undefined) return limitPercent(window.usedFraction);
  return windowReached(window) ? limitPercent(1) : sharedText("limits.unknown");
}

export function LimitPercentage(props: { window: LimitWindow; now?: number; compact?: boolean }) {
  const now = () => props.now ?? Date.now();
  return (
    <Text size="xs" tone={textTone(props.window)} class="tabular-nums shrink-0">
      {props.compact ? compactLimitText(props.window) : limitSummary(props.window, now())}
    </Text>
  );
}

export function LimitUnknown() {
  return (
    <Text size="xs" tone="muted" class="shrink-0">
      {sharedText("limits.unknown")}
    </Text>
  );
}

export function LimitBar(props: { window: LimitWindow; now?: number }) {
  const tone = () => meterTone(props.window);
  return (
    <View class="flex-row items-center gap-2 shrink-0">
      <If when={props.window.usedFraction !== undefined}>
        <UsageMeterGraphic
          variant="bar"
          value={props.window.usedFraction! * 100}
          tone={tone() === "default" ? "quiet" : tone()}
        />
      </If>
      <If when={tone() !== "default"}>
        <LimitPercentage window={props.window} now={props.now} />
      </If>
    </View>
  );
}

function GroupWindows(props: {
  windows: readonly LimitWindow[];
  now: number;
  variant: "compact" | "default";
}) {
  const compact = () => props.variant === "compact";
  const parts = () => partitionGroupWindows(props.windows, props.now);
  return (
    <>
      <Each of={parts().exhausted} key={(w) => w.id}>
        {(window) => {
          const detail = () => limitResetDetail(window(), props.now, compact());
          return (
            <View class="flex-row flex-wrap items-center gap-2">
              <Text size="xs" class="min-w-0 shrink truncate">
                {window().label || window().id}
              </Text>
              <Text size="xs" tone="destructive" class="shrink-0">
                {sharedText("limits.reached")}
              </Text>
              <If when={detail()}>
                <Text size="xs" tone="muted" class="tabular-nums shrink-0">
                  {detail()!}
                </Text>
              </If>
            </View>
          );
        }}
      </Each>
      <If when={parts().metered.length > 0}>
        <UsageMeterList
          variant={props.variant}
          meters={parts().metered.map((window) => {
            const status = statusText(window);
            return {
              key: window.id,
              label: window.label || window.id,
              value: Math.min(100, (window.usedFraction ?? 1) * 100),
              tone: meterTone(window),
              valueText: [
                window.usedFraction === undefined ? "" : limitPercent(window.usedFraction),
                status,
              ]
                .filter(Boolean)
                .join(" · "),
              detail: limitResetDetail(window, props.now, compact()),
            };
          })}
        />
      </If>
    </>
  );
}

export function PlanLimitsHeader(props: {
  row: ProviderLimits;
  now?: number;
  variant?: "compact" | "default";
  bordered?: boolean;
}) {
  const tick = signal(Date.now());
  if (props.now === undefined) {
    const timer = setInterval(() => tick.set(Date.now()), COUNTDOWN_TICK_MS);
    cleanup(() => clearInterval(timer));
  }
  const now = () => props.now ?? tick();
  const variant = () => props.variant ?? "compact";
  const bordered = () => props.bordered ?? true;
  const current = () => props.row.windows.filter((w) => displayableWindow(w, now()));
  const groups = () => windowGroups(current());
  const grouped = () => groups().length > 1 || Boolean(groups()[0]?.group);
  const observed = () => Math.max(0, ...current().map((w) => Number(w.observedAtMs)));
  const stale = () => observed() > 0 && now() - observed() > staleAfterMs;

  return (
    <If when={current().length > 0}>
      <View
        class={bordered() ? "flex-col gap-2 border-b border-border pt-1 pb-2" : "flex-col gap-2"}
      >
        <Each of={groups()} key={(g) => g.group || "__ungrouped__"}>
          {(group) => (
            <View class="flex-col gap-1">
              <If when={grouped() && group().group}>
                <Text size="xs" tone="muted" class="font-medium">
                  {group().group}
                </Text>
              </If>
              <GroupWindows windows={group().windows} now={now()} variant={variant()} />
            </View>
          )}
        </Each>
        <If when={stale()}>
          <Text size="xs" tone="muted">
            {`${limitFreshness(BigInt(observed()), now())} · ${limitReset(BigInt(observed()), now())}`}
          </Text>
        </If>
      </View>
    </If>
  );
}
