import { LimitStatus, type LimitWindow, type ProviderLimits } from "@vandra/app";
import { useEffect, useState } from "react";
import { UsageMeterGraphic, UsageMeterList } from "@/components/usage-meter";
import { t } from "../shared/messages.ts";
import {
  limitFreshness,
  limitPercent,
  limitReset,
  limitResetIn,
  limitSummary,
  staleAfterMs,
  windowPassed,
  windowReached,
} from "./planLimits.ts";

function statusText(window: LimitWindow): string {
  return windowReached(window)
    ? t("limits.reached")
    : window.status === LimitStatus.WARNING
      ? t("limits.warning")
      : "";
}

const meterTone = (window: LimitWindow) =>
  windowReached(window)
    ? "destructive"
    : window.status === LimitStatus.WARNING
      ? "warning"
      : "default";

const textTone = { default: "", warning: "text-warning", destructive: "text-destructive" };

// LimitBar is a plan's tightest window on the model's button: a bar, grey
// while the use is normal, and near the limit or at it, its share too.
export function LimitBar({ window }: { window: LimitWindow }) {
  const tone = meterTone(window);
  return (
    <span className="flex items-center gap-2">
      <UsageMeterGraphic
        variant="bar"
        value={(window.usedFraction ?? 0) * 100}
        tone={tone === "default" ? "quiet" : tone}
        className="w-12 max-sm:w-8"
      />
      {tone !== "default" && <LimitPercentage window={window} />}
    </span>
  );
}

// LimitPercentage names a plan's tightest window and how much of it is
// used, or that it is used up and when it is back: "5h 95%".
export function LimitPercentage({ window }: { window: LimitWindow }) {
  return (
    <span className={`text-xs tabular-nums ${textTone[meterTone(window)]}`}>
      {limitSummary(window, Date.now())}
      {!windowReached(window) && statusText(window) && (
        <span className="sr-only">{` · ${statusText(window)}`}</span>
      )}
    </span>
  );
}

export function LimitUnknown() {
  return <span className="text-muted-foreground text-xs">{t("limits.unknown")}</span>;
}

// Reset times describe the observation; only a new Node row changes status.
// Not selectable, as the menu's items are not: WebKit paints a line
// selected by a triple click across the padding under it, a bar.
export function PlanLimitsHeader({ row }: { row: ProviderLimits }) {
  return (
    <div className="flex select-none flex-col gap-2 border-b pt-1 pb-2">
      <PlanLimitsList row={row} compact />
    </div>
  );
}

// PlanLimitsList shows each of a plan's windows: how much is used, and when
// it resets, both how soon and at what time; compact, one row each,
// saying only when.
export function PlanLimitsList({
  row,
  compact = false,
}: {
  row: ProviderLimits;
  compact?: boolean;
}) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 60_000);
    return () => clearInterval(timer);
  }, []);
  const observed = Math.max(0, ...row.windows.map((w) => Number(w.observedAtMs)));
  return (
    <>
      <UsageMeterList
        variant={compact ? "compact" : "default"}
        meters={row.windows.map((window) => ({
          key: window.id,
          label: window.label || window.id,
          value: windowPassed(window, now) ? 0 : Math.min(100, (window.usedFraction ?? 0) * 100),
          tone: windowPassed(window, now) ? "default" : meterTone(window),
          valueText:
            window.usedFraction === undefined || windowPassed(window, now)
              ? t("limits.unknown")
              : [limitPercent(window.usedFraction), statusText(window)].filter(Boolean).join(" · "),
          detail:
            window.resetsAtMs === 0n ? undefined : (
              <time dateTime={new Date(Number(window.resetsAtMs)).toISOString()}>
                {compact
                  ? limitReset(window.resetsAtMs, now)
                  : `${limitResetIn(window.resetsAtMs, now)} · ${t("limits.resets", { time: limitReset(window.resetsAtMs, now) })}`}
              </time>
            ),
        }))}
      />
      {observed > 0 && now - observed > staleAfterMs && (
        <p className="text-muted-foreground text-xs">
          {`${limitFreshness(BigInt(observed), now)} · ${limitReset(BigInt(observed), now)}`}
        </p>
      )}
    </>
  );
}
