import type { LimitWindow } from "@vandra/app";
import { cn } from "cn";
import { getMessageLocale, t } from "../shared/messages.ts";
import { limitPercent, limitReset, limitResetIn } from "./planLimits.ts";
import { type Axis, at, bar, boundaries, type Tone, tone } from "./quotaTimeline.ts";

// A window's colours: the weekly and the five-hour each its own chart
// colour, both the theme's warning or destructive near the limit.
const fills = {
  week: { default: "bg-chart-1", warning: "bg-warning", destructive: "bg-destructive" },
  fiveHour: { default: "bg-chart-3", warning: "bg-warning", destructive: "bg-destructive" },
};
const washes = {
  week: { default: "bg-chart-1/20", warning: "bg-warning/20", destructive: "bg-destructive/20" },
  fiveHour: {
    default: "bg-chart-3/20",
    warning: "bg-warning/20",
    destructive: "bg-destructive/20",
  },
};
const texts: Record<Tone, string> = {
  default: "",
  warning: "text-warning",
  destructive: "text-destructive",
};

const span = (from: number, to: number) => ({
  insetInlineStart: `${from * 100}%`,
  width: `${(to - from) * 100}%`,
});

// weekdayTime is a reset within the week: its time, after its date when
// not today.
function weekdayTime(ms: bigint, now: number): string {
  const sameDay = new Date(Number(ms)).toDateString() === new Date(now).toDateString();
  return new Intl.DateTimeFormat(getMessageLocale(), {
    ...(sameDay ? {} : { month: "numeric", day: "numeric" }),
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  }).format(Number(ms));
}

// NowLine is now on an axis, at fraction at of it.
export function NowLine({ at }: { at: number }) {
  return (
    <span
      aria-hidden
      className="absolute inset-y-0 w-px bg-foreground"
      style={{ insetInlineStart: `${at * 100}%` }}
    />
  );
}

// QuotaTrack is a window on its axis, as a cell of a source's grid: the
// current window, filled by its use, then the next one outlined.
export function QuotaTrack({
  window,
  kind,
  axis,
  now,
  className,
}: {
  window: LimitWindow | undefined;
  kind: "week" | "fiveHour";
  axis: Axis;
  now: number;
  className?: string;
}) {
  const b = bar(window, axis, now);
  const level = window ? tone(window) : "default";
  const nowAt = at(axis, now);
  return (
    <div className={cn("flex items-center", className)}>
      {/* A plan without such a window shows nothing for it. */}
      {window && (
        <div className="relative h-3 w-full">
          {b && (
            <>
              {/* The fill and the gaps within the window's own corners. */}
              <span
                className={cn("absolute inset-y-0 overflow-hidden rounded-sm", washes[kind][level])}
                style={span(b.from, b.to)}
              >
                <span
                  className={cn("absolute inset-y-0 start-0", fills[kind][level])}
                  style={{ width: `${((b.fill - b.from) / (b.to - b.from)) * 100}%` }}
                />
                {/* A gap at each day's or hour's start, to count them by. */}
                {boundaries()
                  .filter((f) => f > b.from && f < b.to)
                  .map((f) => (
                    <span
                      key={f}
                      aria-hidden
                      className="absolute inset-y-0 w-px bg-background"
                      style={{ insetInlineStart: `${((f - b.from) / (b.to - b.from)) * 100}%` }}
                    />
                  ))}
              </span>
              {b.next && (
                <span
                  className="absolute inset-y-0 rounded-sm inset-ring inset-ring-border"
                  style={{
                    // Apart from the current one by a nudge, within the axis.
                    insetInlineStart: `calc(${b.next.from * 100}% + var(--spacing) * 0.5)`,
                    width: `calc(${(b.next.to - b.next.from) * 100}% - var(--spacing) * 0.5)`,
                  }}
                />
              )}
            </>
          )}
          {/* Now over a window, the board's own line behind it elsewhere. */}
          {b && <NowLine at={nowAt} />}
          {!b && kind === "fiveHour" && (
            <span
              className="absolute inset-y-0 flex items-center ps-2 text-xs text-muted-foreground"
              style={{ insetInlineStart: `${nowAt * 100}%` }}
            >
              {t("quota.notStarted")}
            </span>
          )}
        </div>
      )}
    </div>
  );
}

// QuotaFigures is a window's use and when it resets: the week's at what
// time, the five hours' how soon.
export function QuotaFigures({
  window,
  kind,
  now,
  className,
}: {
  window: LimitWindow | undefined;
  kind: "week" | "fiveHour";
  now: number;
  className?: string;
}) {
  const live = window && Number(window.resetsAtMs) > now;
  // A plan without such a window shows nothing for it, nor one of five
  // hours not started: its bar says so.
  if (!window || (!live && kind === "fiveHour")) return <div className={className} />;
  return (
    <div className={cn("flex items-center gap-2 ps-2 text-xs tabular-nums", className)}>
      <span className={cn("w-8 text-end", window && texts[tone(window)])}>
        {live && window.usedFraction !== undefined
          ? limitPercent(window.usedFraction)
          : t("limits.unknown")}
      </span>
      {live && (
        <time
          className="truncate text-muted-foreground"
          dateTime={new Date(Number(window.resetsAtMs)).toISOString()}
          title={limitReset(window.resetsAtMs, now)}
        >
          {kind === "week"
            ? weekdayTime(window.resetsAtMs, now)
            : limitResetIn(window.resetsAtMs, now)}
        </time>
      )}
    </div>
  );
}
