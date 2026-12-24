import type { Agent, Session, SessionUsage as Usage } from "@vandra/app";
import { UsageMeterBreakdown } from "@/components/usage-meter";
import { formatNumber } from "../shared/format.ts";
import { t } from "../shared/messages.ts";
import { compactAction } from "./compact.ts";
import { reasons } from "./unpriced.ts";
import { compact, money, percent, share, total } from "./usage.ts";

// shown says whether a session has used anything to show.
export const shown = (usage: Usage | undefined): usage is Usage =>
  usage !== undefined && usage.models.length > 0;

// contextText words how much of the context is used: "62k of 200k"; a
// dash for what is unknown, as after a compaction until the next reply.
export const contextText = (usage: Usage) => {
  const used = usage.context > 0n ? compact(Number(usage.context)) : "–";
  return usage.window > 0n ? t("usage.of", { used, window: compact(Number(usage.window)) }) : used;
};

// SessionUsage, in the composer's toolbar, says how full a session's context
// is, and opens on what each kind of token came to, what it cost, and a way
// to compact it.
export function SessionUsage({
  usage,
  session,
  agent,
  onCompact,
  open,
  onOpenChange,
}: {
  usage: Usage;
  session: Session;
  agent: Agent | undefined;
  onCompact: () => void;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const action = compactAction(session, agent);
  const spent = total(usage.models);
  const full = share(usage.context, usage.window);
  return (
    <UsageMeterBreakdown
      value={(full ?? 0) * 100}
      label={t("usage.context")}
      valueText={contextText(usage)}
      open={open}
      onOpenChange={onOpenChange}
      rows={[
        {
          label: t("usage.model"),
          value:
            usage.models.length === 1 ? usage.model : usage.models.map((m) => m.model).join(", "),
        },
        { label: t("usage.input"), value: formatNumber(spent.input), separator: true },
        { label: t("usage.cacheRead"), value: formatNumber(spent.cacheRead) },
        { label: t("usage.cacheWrite"), value: formatNumber(spent.cacheWrite) },
        { label: t("usage.output"), value: formatNumber(spent.output) },
        { label: t("usage.requests"), value: formatNumber(spent.requests) },
        { label: t("usage.cost"), value: money(spent.cost), separator: true },
        ...(spent.estimated > 0
          ? [{ label: t("usage.estimatedRow"), value: money(spent.estimated) }]
          : []),
        ...(spent.unpriced > 0
          ? [
              { label: t("usage.unpricedRow"), value: formatNumber(spent.unpriced) },
              ...reasons(spent.why).map((r) => ({ label: r.label, value: formatNumber(r.n) })),
            ]
          : []),
      ]}
      {...(action.visible
        ? {
            actions: [
              {
                label: t("usage.compact"),
                shortcut: "/compact",
                disabled: !action.enabled,
                onClick: () => {
                  onOpenChange(false);
                  onCompact();
                },
              },
            ],
          }
        : {})}
    >
      {full === undefined ? undefined : percent(full)}
    </UsageMeterBreakdown>
  );
}
