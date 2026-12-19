import { useDraggable } from "@dnd-kit/core";
import { cn } from "cn";
import { ChipDetail, chipVariants } from "@/components/chip";
import { StatusMark } from "@/components/status-mark";
import { useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import type { QuotaSession } from "./quotaSources.ts";

// Where a chip is: under its source, or in the staging tray.
export type ChipPlace = "source" | "tray";

// QuotaChip is a session using a source: its title, a dot while it runs,
// and "next turn" while a move waits for its next turn. A tap opens it,
// or, staged, unstages it; dragging moves it.
export function QuotaChip({
  session,
  place,
  href,
  movable,
  staged,
  waiting,
  onUnstage,
}: {
  session: QuotaSession;
  place: ChipPlace;
  href: string;
  // movable is whether it has a source to move to.
  movable: boolean;
  staged: boolean;
  waiting: boolean;
  onUnstage: () => void;
}) {
  const { setNodeRef, listeners, attributes, isDragging } = useDraggable({
    id: `${place}:${session.key}`,
    data: { session: session.key },
    disabled: !movable,
  });
  // A link still, not the button dnd-kit would make it.
  const { role: _, ...drag } = attributes;
  const masked = useMasking();
  const title = masked ? "***" : session.title || session.id;
  return (
    <li className="flex min-w-0">
      <a
        ref={setNodeRef}
        href={href}
        draggable={false}
        {...listeners}
        {...(movable ? drag : {})}
        title={title}
        onClick={(event) => {
          if (place === "tray") {
            event.preventDefault();
            onUnstage();
          }
        }}
        // A held finger drags: no link menu or selection.
        onContextMenu={(event) => {
          if (matchMedia("(pointer: coarse)").matches) event.preventDefault();
        }}
        className={cn(
          chipVariants({ variant: "muted", size: "md" }),
          "touch-manipulation select-none [-webkit-touch-callout:none]",
          movable && "cursor-grab active:cursor-grabbing",
          (isDragging || (staged && place === "source")) && "opacity-50",
        )}
      >
        {session.running && <StatusMark tone="success" label={t("quota.running")} />}
        <span className="min-w-0 truncate">{title}</span>
        {waiting && <ChipDetail>{t("quota.nextTurn")}</ChipDetail>}
      </a>
    </li>
  );
}
