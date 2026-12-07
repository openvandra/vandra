import { useDroppable } from "@dnd-kit/core";
import { cn } from "cn";
import type { ReactNode } from "react";
import { ChipList } from "@/components/chip";
import { t } from "../shared/messages.ts";

export const TRAY = "staging";

// QuotaTray holds sessions set aside to move: dropped on it, or tapped on
// a touch screen; from it they are dragged to a source, or moved with its
// "Move here".
// chips are list items, one a session staged.
export function QuotaTray({ chips, accepts }: { chips: ReactNode; accepts: boolean }) {
  const { setNodeRef, isOver } = useDroppable({ id: TRAY, disabled: !accepts });
  return (
    <div
      ref={setNodeRef}
      className={cn(
        "flex min-h-12 items-center gap-3 rounded-lg border border-dashed px-3 py-2",
        isOver && accepts && "bg-muted",
      )}
    >
      <span className="shrink-0 text-xs text-muted-foreground">{t("quota.staging")}</span>
      {chips && <ChipList>{chips}</ChipList>}
    </div>
  );
}
