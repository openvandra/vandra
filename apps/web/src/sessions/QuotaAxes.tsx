import { cn } from "cn";
import { useCallback, useRef, useState } from "react";
import { getMessageLocale, t } from "../shared/messages.ts";
import { NowLine } from "./QuotaBar.tsx";
import { type Axis, ticks } from "./quotaTimeline.ts";

// quotaGrid is a source's columns, the axes' too: its name and sessions,
// the timeline, then the figures; on a phone, the name above the rest.
export const quotaGrid =
  "grid grid-cols-[minmax(0,1fr)_7rem] sm:grid-cols-[12rem_minmax(0,1fr)_8rem] sm:grid-rows-[auto_auto_1fr]";

// A label's width, as wide as "12/14" or "04:00" in the axis's type.
const labelWidth = 36;

function Marks({ axis, unit }: { axis: Axis; unit: "days" | "hours" }) {
  const [width, setWidth] = useState(0);
  const measured = useRef<ResizeObserver | null>(null);
  const measure = useCallback((el: HTMLDivElement | null) => {
    measured.current?.disconnect();
    measured.current = null;
    if (!el) return;
    const observer = new ResizeObserver(([entry]) => setWidth(entry?.contentRect.width ?? 0));
    observer.observe(el);
    measured.current = observer;
  }, []);
  const format = new Intl.DateTimeFormat(
    getMessageLocale(),
    unit === "days"
      ? { month: "numeric", day: "numeric" }
      : { hour: "2-digit", minute: "2-digit", hourCycle: "h23" },
  );
  return (
    <div ref={measure} className="relative h-4">
      {ticks(axis, unit, width, labelWidth).map((tick) => (
        <span
          key={tick.ms}
          className="absolute -translate-x-1/2 text-xs leading-4 text-muted-foreground tabular-nums rtl:translate-x-1/2"
          style={{ insetInlineStart: `${tick.at * 100}%` }}
        >
          {format.format(tick.ms)}
        </span>
      ))}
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
        <Marks axis={weeks} unit="days" />
        <Marks axis={hours} unit="hours" />
      </div>
      <div className="flex flex-col justify-end gap-1 pb-2">
        <Key className="bg-chart-1" label={t("quota.week")} />
        <Key className="bg-chart-3" label={t("quota.fiveHour")} />
      </div>
    </div>
  );
}
