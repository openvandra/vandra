import { LimitStatus, type LimitWindow, type ProviderLimits } from "@vandra/app";
import { useEffect, useState } from "react";
import { UsageMeterGraphic, UsageMeterList } from "@/components/usage-meter";
import { useIsMobile } from "@/hooks/use-mobile";
import { t } from "../shared/messages.ts";
import {
  displayableWindow,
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
  const compact = useIsMobile();
  if (window.usedFraction === undefined)
    return <LimitPercentage window={window} compact={compact} />;
  const tone = meterTone(window);
  return (
    <span className="flex items-center gap-2">
      <UsageMeterGraphic
        variant="bar"
        value={window.usedFraction * 100}
        tone={tone === "default" ? "quiet" : tone}
        className="w-12 max-sm:w-8"
      />
      {tone !== "default" && <LimitPercentage window={window} compact={compact} />}
    </span>
  );
}

// LimitPercentage names a plan's tightest window and how much of it is
// used, or that it is used up and when it is back: "5h 95%".
export function LimitPercentage({ window, compact }: { window: LimitWindow; compact?: boolean }) {
  const summary = limitSummary(window, Date.now());
  const tone = meterTone(window);
  const warning = tone === "warning" && (
    <span className="sr-only">{` · ${t(compact ? "limits.nearLimit" : "limits.warning")}`}</span>
  );
  if (compact) {
    return (
      <span
        className={`max-w-12 shrink-0 truncate text-xs whitespace-nowrap tabular-nums ${textTone[tone]}`}
        title={summary}
      >
        {windowReached(window) ? t("limits.fullShort") : limitPercent(window.usedFraction!)}
        {warning}
      </span>
    );
  }
  return (
    <span className={`text-xs whitespace-nowrap tabular-nums ${textTone[tone]}`}>
      {summary}
      {warning}
    </span>
  );
}

export function LimitUnknown({ short = false }: { short?: boolean }) {
  return (
    <span className="shrink-0 text-muted-foreground text-xs">
      {short ? t("limits.placeholder") : t("limits.unknown")}
    </span>
  );
}

// Reset times describe the observation; only a new Node row changes status.
// Not selectable, as the menu's items are not: WebKit paints a line
// selected by a triple click across the padding under it, a bar.
export function PlanLimitsHeader({ row }: { row: ProviderLimits | undefined }) {
  return (
    <div className="flex select-none flex-col gap-2 border-b pt-1 pb-2">
      {row ? <PlanLimitsList row={row} compact /> : <LimitUnknown />}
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
  const windows = compact ? row.windows.filter((w) => displayableWindow(w, now)) : row.windows;
  if (compact && !windows.length) return <LimitUnknown />;
  const observed = Math.max(0, ...windows.map((w) => Number(w.observedAtMs)));
  const exhausted: LimitWindow[] = [];
  const metered: LimitWindow[] = [];
  for (const w of windows) {
    if (w.usedFraction === undefined && windowReached(w) && !windowPassed(w, now))
      exhausted.push(w);
    else metered.push(w);
  }
  return (
    <>
      {exhausted.map((window) => (
        <div key={window.id} className="flex min-w-0 flex-wrap items-center gap-x-2 text-xs">
          <span className="min-w-0 truncate">{window.label || window.id}</span>
          <span className="text-destructive">{t("limits.reached")}</span>
          {window.resetsAtMs !== 0n && (
            <time
              className="text-muted-foreground tabular-nums"
              dateTime={new Date(Number(window.resetsAtMs)).toISOString()}
            >
              {t("limits.resets", { time: limitReset(window.resetsAtMs, now) })}
            </time>
          )}
        </div>
      ))}
      {metered.length > 0 && (
        <UsageMeterList
          variant={compact ? "compact" : "default"}
          meters={metered.map((window) => ({
            key: window.id,
            label: window.label || window.id,
            value: windowPassed(window, now) ? 0 : Math.min(100, (window.usedFraction ?? 0) * 100),
            tone: windowPassed(window, now) ? "default" : meterTone(window),
            valueText:
              window.usedFraction === undefined || windowPassed(window, now)
                ? t("limits.placeholder")
                : [limitPercent(window.usedFraction), statusText(window)]
                    .filter(Boolean)
                    .join(" · "),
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
      )}
      {observed > 0 && now - observed > staleAfterMs && (
        <p className="text-muted-foreground text-xs">
          {`${limitFreshness(BigInt(observed), now)} · ${limitReset(BigInt(observed), now)}`}
        </p>
      )}
    </>
  );
}
