import { UserIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { ShareLevel, ShareScope } from "@vandra/app";
import { Chip } from "@/components/chip";
import { Badge } from "@/components/ui/badge";
import { getMessageLocale, t } from "../shared/messages.ts";

export const guestLevel = (level: ShareLevel) =>
  t(
    (["guest.view", "guest.view", "guest.message", "guest.approve", "guest.manage"] as const)[
      level
    ] ?? "guest.view",
  );
const guestExpiry = (ms: bigint) =>
  ms === 0n
    ? t("guest.never")
    : t("guest.until", {
        date: new Date(Number(ms)).toLocaleDateString(getMessageLocale(), {
          month: "short",
          day: "numeric",
        }),
      });
export const guestScope = (scope: ShareScope | undefined) =>
  t(
    scope?.kind.case === "from"
      ? "guest.from"
      : scope?.kind.case === "snapshot"
        ? "guest.snapshot"
        : "guest.whole",
  );

export function GuestLabels({
  sharer,
  level,
  expiresMs,
  showSharer = true,
  compact = true,
}: {
  showSharer?: boolean;
  compact?: boolean;
  sharer: string;
  level: ShareLevel;
  expiresMs: bigint;
}) {
  return (
    <div
      className={
        compact
          ? "flex items-center gap-2 max-sm:pe-2"
          : "flex min-w-0 flex-wrap items-center gap-2"
      }
    >
      {showSharer && (
        <Chip>
          <HugeiconsIcon icon={UserIcon} strokeWidth={2} />
          <span className="truncate">{sharer || t("guest.shared")}</span>
        </Chip>
      )}
      <Badge variant="outline">{guestLevel(level)}</Badge>
      <span
        className={
          compact ? "text-xs text-muted-foreground max-sm:hidden" : "text-xs text-muted-foreground"
        }
      >
        {guestExpiry(expiresMs)}
      </span>
    </div>
  );
}
