import { cn } from "cn";
import { getMessageLocale, t } from "../shared/messages.ts";
import { NowLine } from "./QuotaBar.tsx";
import { type Axis, ticks } from "./quotaTimeline.ts";

// quotaGrid is a source's columns, the axes' too: its name and sessions,
// the timeline, then the figures; on a phone, the name above the rest.
export const quotaGrid =
  "grid grid-cols-[minmax(0,1fr)_7rem] sm:grid-cols-[12rem_minmax(0,1fr)_8rem] sm:grid-rows-[auto_auto_1fr]";

// Too near an end, a mark's label would be cut off; too near the middle,
// crossed by now's line.
const inside = (at: number) => at > 0.04 && at < 0.96;
const clear = (at: number) => Math.abs(at - 0.5) > 0.04;

function Marks({ axis, step }: { axis: Axis; step: "days" | "hours" }) {
  const format = new Intl.DateTimeFormat(
    getMessageLocale(),
    step === "days"
      ? { month: "numeric", day: "numeric" }
      : { hour: "2-digit", minute: "2-digit", hourCycle: "h23" },
  );
  return (
    <div className="relative h-4">
      {ticks(axis, step)
        .filter((tick) => inside(tick.at))
        .map(
          (tick, i) =>
            clear(tick.at) && (
              <span
                key={tick.ms}
                // On a phone, every other one: there is room for no more.
                className={cn(
                  "absolute -translate-x-1/2 text-xs leading-4 text-muted-foreground tabular-nums rtl:translate-x-1/2",
                  i % 2 === 1 && "max-sm:hidden",
                )}
                style={{ insetInlineStart: `${tick.at * 100}%` }}
              >
                {format.format(tick.ms)}
              </span>
            ),
        )}
    </div>
  );
}

function Key({ className, label }: { className: string; label: string }) {
  return (
    <span className="flex h-4 items-center gap-1 ps-2 text-xs text-muted-foreground">
      {/* grid: mark (a swatch) */}
      <span aria-hidden className={cn("size-2 rounded-xs", className)} />
      {label}
    </span>
  );
}

// QuotaAxes are the timeline's two axes, two weeks and ten hours, now in
// the middle of both.
export function QuotaAxes({ weeks, hours }: { weeks: Axis; hours: Axis }) {
  return (
    <div aria-hidden className={cn(quotaGrid, "border-b")}>
      <div className="max-sm:hidden" />
      <div className="relative flex flex-col gap-1 pb-2">
        <NowLine />
        <span className="relative h-4 w-full">
          <span className="absolute start-1/2 -translate-x-1/2 bg-background px-1 text-xs leading-4 font-medium rtl:translate-x-1/2">
            {t("quota.now")}
          </span>
        </span>
        <Marks axis={weeks} step="days" />
        <Marks axis={hours} step="hours" />
      </div>
      <div className="flex flex-col justify-end gap-1 pb-2">
        <Key className="bg-chart-1" label={t("quota.week")} />
        <Key className="bg-chart-3" label={t("quota.fiveHour")} />
      </div>
    </div>
  );
}
