import { useDroppable } from "@dnd-kit/core";
import type { LimitWindow } from "@vandra/app";
import { cn } from "cn";
import type { ReactNode } from "react";
import { ChipList } from "@/components/chip";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Masked, useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { quotaGrid } from "./QuotaAxes.tsx";
import { QuotaFigures, QuotaTrack } from "./QuotaBar.tsx";
import type { QuotaSource } from "./quotaSources.ts";
import { type Axis, planGroups } from "./quotaTimeline.ts";

// QuotaSourceRow is a source: its name, the sessions using it, and its
// plan's weekly and five-hour windows on their axes, a row for each
// allowance the plan meters apart. A session dragged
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
  const masked = useMasking();
  const groups = planGroups(source.limits);
  const name = (group: string, first: boolean) => (
    <div className="col-span-2 flex min-w-0 flex-col gap-1 py-3 sm:col-span-1 sm:row-span-2 sm:pe-4">
      {first && (
        <div className="flex min-w-0 items-center gap-2">
          <span className="truncate text-sm font-medium">
            <Masked value={source.name} />
          </span>
          {source.exit && <Badge variant="outline">{t("quota.exit")}</Badge>}
        </div>
      )}
      {group && <span className="truncate text-xs text-muted-foreground">{group}</span>}
    </div>
  );
  return (
    <section
      ref={setNodeRef}
      aria-label={masked ? "***" : source.name}
      className={cn("border-b", isOver && accepts && "bg-muted")}
    >
      {groups.length === 0 ? (
        <div className={quotaGrid}>
          {name("", true)}
          <div className="max-sm:hidden sm:col-span-2 sm:row-span-2" />
        </div>
      ) : (
        // Each allowance of the plan a row of its own, as agy's model groups.
        groups.map(({ group, week, fiveHour: five }, i) => {
          // A plan of a week alone has no row for five hours, nor one whose
          // windows have none of them started: one "not started" says it.
          const fiveHour = five && (started(week, now) || started(five, now)) ? five : undefined;
          return (
            <div key={group} className={quotaGrid}>
              {name(group, i === 0)}
              <QuotaTrack
                window={week}
                kind="week"
                axis={weeks}
                now={now}
                className={cn("min-h-6 sm:pt-3", !fiveHour && "pb-3")}
              />
              <QuotaFigures
                window={week}
                kind="week"
                now={now}
                className={cn("sm:pt-3", !fiveHour && "pb-3")}
              />
              {fiveHour && (
                <>
                  <QuotaTrack
                    window={fiveHour}
                    kind="fiveHour"
                    axis={hours}
                    now={now}
                    className="min-h-6 pb-3"
                  />
                  <QuotaFigures window={fiveHour} kind="fiveHour" now={now} className="pb-3" />
                </>
              )}
            </div>
          );
        })
      )}
      {/* The sessions on it in a row under it all, as on a phone. */}
      {(chips || onMoveHere) && (
        <div className="pb-3">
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
        </div>
      )}
    </section>
  );
}

const started = (w: LimitWindow | undefined, now: number) =>
  w !== undefined && Number(w.resetsAtMs) > now;
