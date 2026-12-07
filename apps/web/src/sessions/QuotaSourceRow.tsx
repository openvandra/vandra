import { useDroppable } from "@dnd-kit/core";
import { cn } from "cn";
import type { ReactNode } from "react";
import { ChipList } from "@/components/chip";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { t } from "../shared/messages.ts";
import { quotaGrid } from "./QuotaAxes.tsx";
import { NowLine, QuotaFigures, QuotaTrack } from "./QuotaBar.tsx";
import type { QuotaSource } from "./quotaSources.ts";
import { type Axis, planWindows } from "./quotaTimeline.ts";

// QuotaSourceRow is a source: its name, the sessions using it, and its
// plan's weekly and five-hour windows on their axes. A session dragged
// over it, or the staged ones, can be moved to it where allowed.
export function QuotaSourceRow({
  source,
  weeks,
  hours,
  now,
  chips,
  accepts,
  onMoveHere,
}: {
  source: QuotaSource;
  weeks: Axis;
  hours: Axis;
  now: number;
  // chips are list items, one a session using it.
  chips: ReactNode;
  // accepts is whether the session being dragged may move here.
  accepts: boolean;
  // onMoveHere moves the staged sessions here, those that may.
  onMoveHere: (() => void) | undefined;
}) {
  const { setNodeRef, isOver } = useDroppable({ id: source.id, disabled: !accepts });
  const { week, fiveHour } = planWindows(source.limits);
  const metered = week !== undefined || fiveHour !== undefined;
  return (
    <section
      ref={setNodeRef}
      aria-label={source.name}
      className={cn(quotaGrid, "border-b", isOver && accepts && "bg-muted")}
    >
      <div className="col-span-2 flex min-w-0 flex-col gap-2 py-3 sm:col-span-1 sm:row-span-3 sm:pe-4">
        <div className="flex min-w-0 items-center gap-2">
          <span className="truncate text-sm font-medium">{source.name}</span>
          {source.exit && <Badge variant="outline">{t("quota.exit")}</Badge>}
        </div>
        {(chips || onMoveHere) && (
          <ChipList>
            {chips}
            {onMoveHere && (
              <li>
                <Button size="sm" variant="outline" onClick={onMoveHere}>
                  {t("quota.moveHere")}
                </Button>
              </li>
            )}
          </ChipList>
        )}
      </div>
      {metered ? (
        <>
          <QuotaTrack
            window={week}
            kind="week"
            axis={weeks}
            now={now}
            className="min-h-8 sm:pt-3"
          />
          <QuotaFigures window={week} kind="week" now={now} className="sm:pt-3" />
          <QuotaTrack
            window={fiveHour}
            kind="fiveHour"
            axis={hours}
            now={now}
            className="min-h-8 pb-3"
          />
          <QuotaFigures window={fiveHour} kind="fiveHour" now={now} className="pb-3" />
          {/* Under the bars, as far down as the sessions go. */}
          <div className="relative max-sm:hidden">
            <NowLine />
          </div>
        </>
      ) : (
        <div className="relative max-sm:hidden sm:row-span-3">
          <NowLine />
        </div>
      )}
    </section>
  );
}
