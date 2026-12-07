import { useDraggable } from "@dnd-kit/core";
import { cn } from "cn";
import { ChipDetail, chipVariants } from "@/components/chip";
import { StatusMark } from "@/components/status-mark";
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from "@/components/ui/context-menu";
import { t } from "../shared/messages.ts";
import type { QuotaSession } from "./quotaSources.ts";

// Where a chip is: under its source, or in the staging tray.
export type ChipPlace = "source" | "tray";

// A touch screen stages a chip with a tap; a mouse opens its session
// with a click and moves it by dragging.
const touch = () => matchMedia("(pointer: coarse)").matches;

// QuotaChip is a session using a source: its title, a dot while it runs,
// and "next turn" while a move waits for its next turn.
export function QuotaChip({
  session,
  place,
  href,
  movable,
  staged,
  waiting,
  otherAgent,
  onStage,
  onOtherAgent,
}: {
  session: QuotaSession;
  place: ChipPlace;
  href: string;
  // movable is whether it has a source of its agent to move to.
  movable: boolean;
  staged: boolean;
  waiting: boolean;
  // otherAgent is whether another agent's source would take it.
  otherAgent: boolean;
  onStage: (staged: boolean) => void;
  onOtherAgent: () => void;
}) {
  const { setNodeRef, listeners, attributes, isDragging } = useDraggable({
    id: `${place}:${session.key}`,
    data: { session: session.key },
    disabled: !movable,
  });
  // A link still, not the button dnd-kit would make it.
  const { role: _, ...drag } = attributes;
  const title = session.title || session.id;
  return (
    <li className="flex min-w-0">
      <ContextMenu>
        <ContextMenuTrigger
          render={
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
                  onStage(false);
                } else if (touch()) {
                  event.preventDefault();
                  if (movable) onStage(!staged);
                }
              }}
              className={cn(
                chipVariants({ variant: "muted", size: "md" }),
                "touch-manipulation",
                movable && "cursor-grab active:cursor-grabbing",
                (isDragging || (staged && place === "source")) && "opacity-50",
              )}
            />
          }
        >
          {session.running && <StatusMark tone="success" label={t("quota.running")} />}
          <span className="min-w-0 truncate">{title}</span>
          {waiting && <ChipDetail>{t("quota.nextTurn")}</ChipDetail>}
        </ContextMenuTrigger>
        <ContextMenuContent>
          <ContextMenuItem render={<a href={href} />}>{t("quota.open")}</ContextMenuItem>
          {movable && (
            <ContextMenuItem onClick={() => onStage(!staged)}>
              {staged ? t("quota.unstage") : t("quota.stage")}
            </ContextMenuItem>
          )}
          {otherAgent && (
            <>
              <ContextMenuSeparator />
              <ContextMenuItem onClick={onOtherAgent}>{t("quota.otherAgent")}</ContextMenuItem>
            </>
          )}
        </ContextMenuContent>
      </ContextMenu>
    </li>
  );
}
