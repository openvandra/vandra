import { type AuditEvent, AuditKind, type Share } from "@vandra/app";
import { t } from "../shared/messages.ts";
import { relative } from "./PastSessions.tsx";
import { Stats } from "./Stats.tsx";
import type { SharedRow } from "./sharedRows.ts";
import { guestPersonKey, type Located, sharingStats } from "./sharing.ts";
export function PersonStats({
  shares,
  incoming,
  audit,
  person,
  now,
}: {
  shares: Located<Share>[];
  incoming: SharedRow[];
  audit: Located<AuditEvent>[];
  person: string;
  now: number;
}) {
  const anonymous = person.startsWith("share:");
  const stats = sharingStats(shares, incoming, audit, now);
  const turns = audit.filter(
    (e) =>
      e.row.guest &&
      guestPersonKey(e.node, e.row.guest) === person &&
      e.row.kind === AuditKind.GUEST_SENT &&
      Number(e.row.atMs) >= stats.days[0]!.day,
  ).length;
  const last = Math.max(0, ...shares.map((s) => Number(s.row.lastSeenMs)));
  return (
    <Stats
      stats={[
        ...(!anonymous ? [{ label: t("sharing.withMe"), value: stats.conversationsWithMe }] : []),
        { label: t("sharing.byMe"), value: stats.conversationsByMe },
        { label: t("sharing.turns"), value: turns },
        {
          label: t("share.lastSeen"),
          value: stats.activeNow
            ? t("share.active")
            : last
              ? relative(last, now)
              : t("sharing.unknown"),
        },
      ]}
    />
  );
}
