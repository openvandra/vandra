import { type AuditEvent, AuditKind, type Share } from "@vandra/app";
import { Bar, BarChart, CartesianGrid, XAxis, YAxis } from "recharts";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { StatusMark } from "@/components/status-mark";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import {
  ChartContainer,
  ChartLegend,
  ChartLegendContent,
  ChartTooltip,
  ChartTooltipContent,
} from "@/components/ui/chart";
import {
  Item,
  ItemContent,
  ItemGroup,
  ItemLink,
  ItemMedia,
  ItemMeta,
  ItemTitle,
} from "@/components/ui/item";
import { EmptyNote } from "../shared/EmptyNote.tsx";
import { dateTimeFormat, formatNumber } from "../shared/format.ts";
import { t } from "../shared/messages.ts";
import { ceiling } from "./DayChart.tsx";
import { GuestName } from "./GuestName.tsx";
import { relative } from "./PastSessions.tsx";
import { routeHref } from "./route.ts";
import { Stats } from "./Stats.tsx";
import type { SharedRow } from "./sharedRows.ts";
import {
  guestPersonKey,
  type Located,
  liveShares,
  shareHex,
  sharePersonKey,
  sharingStats,
} from "./sharing.ts";

const date = dateTimeFormat({ month: "short", day: "numeric" });
export function SharingOverview({
  shares,
  incoming,
  audit,
  now,
}: {
  shares: Located<Share>[];
  incoming: SharedRow[];
  audit: Located<AuditEvent>[];
  now: number;
}) {
  const stats = sharingStats(shares, incoming, audit, now);
  const people = new Map<
    string,
    {
      name: string;
      anonymous: boolean;
      online: boolean;
      last: number;
      turns: number;
      views: number;
    }
  >();
  for (const { node, row } of liveShares(shares)) {
    const id = sharePersonKey(node, row);
    const p = people.get(id) ?? {
      name: row.granteeName || shareHex(row.grantee).slice(0, 12),
      anonymous: row.anonymous,
      online: false,
      last: 0,
      turns: 0,
      views: 0,
    };
    p.online ||= row.guests > 0;
    p.last = Math.max(p.last, Number(row.lastSeenMs));
    people.set(id, p);
  }
  const since = stats.days[0]!.day;
  for (const { node, row } of audit) {
    if (!row.guest || Number(row.atMs) < since) continue;
    const p = people.get(guestPersonKey(node, row.guest));
    if (!p) continue;
    if (row.kind === AuditKind.GUEST_SENT) p.turns++;
    if (row.kind === AuditKind.GUEST_VIEWED) p.views++;
  }
  return (
    <div className="grid gap-8">
      <Stats
        stats={[
          {
            label: t("sharing.withMe"),
            value: stats.peopleWithMe,
            detail: t("sharing.peopleChats", {
              people: stats.peopleWithMe,
              chats: stats.conversationsWithMe,
            }),
          },
          {
            label: t("sharing.byMe"),
            value: stats.peopleByMe,
            detail: t("sharing.peopleChats", {
              people: stats.peopleByMe,
              chats: stats.conversationsByMe,
            }),
          },
          { label: t("sharing.activeNow"), value: stats.activeNow },
          { label: t("sharing.conversations"), value: stats.conversationsByMe },
          { label: t("sharing.pendingLinks"), value: stats.pendingLinks },
          { label: t("sharing.expiringSoon"), value: stats.expiringSoon },
        ]}
      />
      <Card>
        <CardHeader>
          <CardTitle role="heading" aria-level={2}>
            {t("sharing.guestActivity")}
          </CardTitle>
        </CardHeader>
        <CardContent>
          <GuestActivity days={stats.days} />
        </CardContent>
      </Card>
      <AgentAppProjectSection title={t("sharing.guests")}>
        {!people.size && <EmptyNote label={t("sharing.noPeople")} />}
        {people.size > 0 && (
          <ItemGroup>
            {[...people]
              .sort((a, b) => b[1].turns - a[1].turns)
              .map(([id, p]) => (
                <Item key={id} role="listitem" size="compact">
                  <ItemMedia variant="icon">
                    <StatusMark
                      tone={p.online ? "success" : "neutral"}
                      label={p.online ? t("share.active") : t("share.lastSeen")}
                    />
                  </ItemMedia>
                  <ItemContent className="min-w-0">
                    <ItemTitle>
                      <ItemLink href={routeHref({ kind: "sharing", person: id })}>
                        <GuestName name={p.name} anonymous={p.anonymous} />
                      </ItemLink>
                    </ItemTitle>
                  </ItemContent>
                  <ItemMeta>
                    {t("sharing.sent", { n: p.turns, views: p.views })} ·{" "}
                    {p.online
                      ? t("share.active")
                      : p.last
                        ? relative(p.last, now)
                        : t("sharing.unknown")}
                  </ItemMeta>
                </Item>
              ))}
          </ItemGroup>
        )}
      </AgentAppProjectSection>
    </div>
  );
}
function GuestActivity({ days }: { days: ReturnType<typeof sharingStats>["days"] }) {
  const data = days.map((d) => ({ ...d, date: date(d.day) }));
  const top = ceiling(Math.max(...days.map((d) => d.turns + d.views)));
  return (
    <ChartContainer
      className="aspect-auto h-64 w-full"
      role="img"
      config={{
        turns: { label: t("sharing.turns"), color: "var(--chart-1)" },
        views: { label: t("sharing.views"), color: "var(--chart-2)" },
      }}
      aria-label={t("sharing.guestActivity")}
    >
      <BarChart accessibilityLayer data={data} barCategoryGap="60%">
        <CartesianGrid vertical={false} />
        <XAxis dataKey="date" axisLine={false} tickLine={false} interval={6} />
        <YAxis
          width="auto"
          axisLine={false}
          tickLine={false}
          domain={[0, top]}
          allowDecimals={false}
          tickFormatter={formatNumber}
        />
        <ChartTooltip
          content={({ active, label, payload }) => (
            <ChartTooltipContent
              active={active}
              label={label}
              payload={payload.map((item) =>
                typeof item.value === "number"
                  ? { ...item, value: formatNumber(item.value) }
                  : item,
              )}
            />
          )}
        />
        <ChartLegend content={<ChartLegendContent />} />
        <Bar dataKey="turns" stackId="activity" fill="var(--color-turns)" radius={[0, 0, 4, 4]} />
        <Bar dataKey="views" stackId="activity" fill="var(--color-views)" radius={[4, 4, 0, 0]} />
      </BarChart>
    </ChartContainer>
  );
}
