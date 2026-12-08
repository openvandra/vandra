import { cn } from "cn";
import { useCallback, useRef, useState } from "react";
import { getMessageLocale, t } from "../shared/messages.ts";
import { ticks } from "./quotaTimeline.ts";

// quotaGrid is a source's columns, the axes' too: its name and sessions,
// the timeline, then the figures; on a phone, the name above the rest.
export const quotaGrid =
  "grid grid-cols-[minmax(0,1fr)_7rem] sm:grid-cols-[12rem_minmax(0,1fr)_8rem] sm:grid-rows-[auto_auto_1fr]";

// A label's width, as wide as "+6d" or "−6 小时" in the axis's type.
const labelWidth = 40;

// Marks are an axis's cells from now, now itself named on the days' alone.
function Marks({ unit }: { unit: "day" | "hour" }) {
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
  const format = new Intl.NumberFormat(getMessageLocale(), {
    style: "unit",
    unit,
    unitDisplay: "narrow",
    signDisplay: "exceptZero",
  });
  return (
    <div ref={measure} className="relative h-4">
      {ticks(width, labelWidth).map((tick) => (
        <span
          key={tick.cells}
          className="absolute -translate-x-1/2 text-xs leading-4 text-muted-foreground tabular-nums rtl:translate-x-1/2"
          style={{ insetInlineStart: `${tick.at * 100}%` }}
        >
          {tick.cells !== 0
            ? format.format(tick.cells).replace("-", "\u2212")
            : unit === "day" && t("quota.now")}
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

// QuotaAxes are the timeline's two axes, fourteen days and fourteen
// hours, their cells one above the other, now in the middle of both.
export function QuotaAxes() {
  return (
    <div aria-hidden className={cn(quotaGrid, "border-b")}>
      <div className="max-sm:hidden" />
      <div className="relative flex flex-col justify-end gap-1 pb-2">
        <Marks unit="day" />
        <Marks unit="hour" />
        {/* The board's now line, from under its label. */}
        <span className="absolute bottom-0 start-1/2 h-2 w-px bg-foreground/30" />
      </div>
      <div className="flex flex-col justify-end gap-1 pb-2">
        <Key className="bg-chart-1" label={t("quota.week")} />
        <Key className="bg-chart-3" label={t("quota.fiveHour")} />
      </div>
    </div>
  );
}

// NowRule is now down the whole board, under the axes, behind what is on
// it: in the timeline's column, at its middle.
export function NowRule() {
  return (
    <div aria-hidden className={cn(quotaGrid, "pointer-events-none absolute inset-0 -z-10")}>
      <div className="relative row-span-full sm:col-start-2">
        <span className="absolute inset-y-0 start-1/2 w-px bg-foreground/30" />
      </div>
    </div>
  );
}
