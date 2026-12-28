import { LimitStatus, type LimitWindow, type ProviderLimits } from "@vandra/app";
import { Text, UsageMeterGraphic, UsageMeterList } from "agentui/native";
import { View } from "nsh";
import {
  limitFreshness,
  limitPercent,
  limitReset,
  limitSummary,
  staleAfterMs,
  windowPassed,
  windowReached,
} from "../shared/planLimits.ts";
import { sharedText } from "./messages.ts";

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

export function PlanLimitsHeader(props: { row: ProviderLimits; now?: number }) {
  const now = () => props.now ?? Date.now();
  const current = () =>
    props.row.windows.filter(
      (w) => !windowPassed(w, now()) && (w.usedFraction !== undefined || windowReached(w)),
    );
  const observed = () => Math.max(0, ...current().map((w) => Number(w.observedAtMs)));
  const stale = () => observed() > 0 && now() - observed() > staleAfterMs;
  return (
    <If when={current().length > 0}>
      <View class="flex-col gap-2 border-b border-border pt-1 pb-2">
        <UsageMeterList
          variant="compact"
          meters={current().map((window) => {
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
              detail: window.resetsAtMs === 0n ? undefined : limitReset(window.resetsAtMs, now()),
            };
          })}
        />
        <If when={stale()}>
          <Text size="xs" tone="muted">
            {`${limitFreshness(BigInt(observed()), now())} · ${limitReset(BigInt(observed()), now())}`}
          </Text>
        </If>
      </View>
    </If>
  );
}
