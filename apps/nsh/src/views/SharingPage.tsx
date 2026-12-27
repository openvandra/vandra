import {
  type AuditEvent,
  AuditKind,
  type Review,
  type Share,
  ShareLevel,
  ShareState,
} from "@vandra/app";
import {
  AgentAppPage,
  AgentAppProjectSection,
  Badge,
  Button,
  Card,
  CardContent,
  CardHeader,
  CardTitle,
  ChartAxis,
  ChartBar,
  ChartContainer,
  ChartGrid,
  ChartLegendContent,
  ChartPlot,
  Empty,
  EmptyHeader,
  EmptyTitle,
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemMeta,
  ItemTitle,
  Stat,
  StatDetail,
  StatGrid,
  StatLabel,
  StatusMark,
  StatValue,
  Text,
} from "agentui/native";
import { platform, signal, View, windowSize } from "nsh";
import { currentLanguage } from "../language.ts";
import { sharedText } from "./messages.ts";
import { pairExpiryTime } from "./pairExpiry.ts";
import { ReviewRequest } from "./ReviewRequest.tsx";
import { SharingOutgoingTable } from "./SharingOutgoingTable.tsx";
import {
  filterAudit,
  guestActivity,
  guestPersonKey,
  type Located,
  type SharedRow,
  shareHex,
  sharePersonKey,
  sharingStats,
} from "./sharing.ts";
import { WorkspaceChoice } from "./WorkspaceChoice.tsx";

export type SharingView = "overview" | "by-me" | "with-me" | "reviews" | "activity";
export type ReviewState = {
  pending?: boolean;
  uncertain?: boolean;
  accepted?: boolean;
  error?: string;
};
export function SharingPage(props: {
  view: SharingView;
  outgoing: Located<Share>[];
  incoming: SharedRow[];
  reviews: Located<Review>[];
  audit: Located<AuditEvent>[];
  now: number;
  busy?: boolean;
  pendingActions?: ReadonlySet<string>;
  reviewStates?: ReadonlyMap<string, ReviewState>;
  onOpenPerson?: (person: string) => void;
  onOpenSession?: (node: string, id: string) => void;
  sessionTitle?: (node: string, id: string) => string;
  onOpenShared?: (id: string) => void;
  onRevoke?: (node: string, id: Uint8Array) => void;
  onRemoveShared?: (id: string, nodes: string[]) => void;
  onReview?: (node: string, id: string, allow: boolean) => void;
  onCheckReview?: (node: string, id: string) => void;
  onPasteInvite?: () => void;
}) {
  const page = signal(0);
  const width = signal(0);
  // An open foldable is a wide window, but the page has only its half of it.
  const tabular = () => windowSize().width >= 768 && (platform.idiom !== "phone" || width() >= 640);
  const person = signal("all");
  const conversation = signal("all");
  const kind = signal("all");
  const people = () => {
    const names = new Map<string, string>();
    for (const entry of props.outgoing)
      if (entry.row.grantee.length)
        names.set(
          sharePersonKey(entry.node, entry.row),
          entry.row.granteeName || sharedText("share.guest"),
        );
    for (const entry of props.audit)
      if (entry.row.guest)
        names.set(
          guestPersonKey(entry.node, entry.row.guest),
          entry.row.guest.name || sharedText("share.guest"),
        );
    return [...names].map(([value, label]) => ({ value, label }));
  };
  const conversations = () => [
    ...new Map(
      props.audit
        .filter((entry) => entry.row.session)
        .map((entry) => [
          `${entry.node}:${entry.row.session}`,
          {
            value: `${entry.node}:${entry.row.session}`,
            label:
              props.sessionTitle?.(entry.node, entry.row.session) || sharedText("session.untitled"),
          },
        ]),
    ).values(),
  ];
  const filtered = () => {
    const at = conversation().indexOf(":");
    return filterAudit(props.audit, props.outgoing, {
      person: person() === "all" ? undefined : person(),
      node: at < 0 ? undefined : conversation().slice(0, at),
      session: at < 0 ? undefined : conversation().slice(at + 1),
      kind: kind() === "all" ? undefined : Number(kind()),
    });
  };

  const currentPage = () => Math.min(page(), Math.max(0, Math.ceil(filtered().length / 100) - 1));
  const stats = () => sharingStats(props.outgoing, props.incoming, props.now);
  const activity = () => guestActivity(props.outgoing, props.audit, props.now);
  const chartTop = () => {
    const n = Math.max(...activity().days.map((day) => day.turns + day.views));
    if (n <= 0) return 1;
    const power = 10 ** Math.floor(Math.log10(n));
    return ([1, 2, 5, 10].find((multiple) => multiple * power >= n) ?? 10) * power;
  };
  const lastSeen = (ms: number) => {
    const minutes = Math.max(0, Math.round((props.now - ms) / 60000));
    const [amount, unit] =
      minutes < 60
        ? [minutes, "minute"]
        : minutes < 1440
          ? [Math.round(minutes / 60), "hour"]
          : [Math.round(minutes / 1440), "day"];
    return new Intl.RelativeTimeFormat(currentLanguage(), { numeric: "auto" }).format(
      -amount,
      unit as Intl.RelativeTimeFormatUnit,
    );
  };
  const levelLabel = (level: ShareLevel) =>
    sharedText(
      level === ShareLevel.MESSAGE
        ? "guest.message"
        : level === ShareLevel.APPROVE
          ? "guest.approve"
          : level === ShareLevel.MANAGE
            ? "guest.manage"
            : "guest.view",
    );
  const expires = (ms: bigint) =>
    ms ? new Date(Number(ms)).toLocaleString() : sharedText("share.never");
  const title = () =>
    props.view === "overview"
      ? sharedText("sharing.title")
      : sharedText(
          (
            {
              "by-me": "sharing.byMe",
              "with-me": "sharing.withMe",
              reviews: "sharing.reviews",
              activity: "sharing.activity",
            } as const
          )[props.view],
        );
  const eventName = (kind: number) => {
    const key = `sharing.event${kind}` as Parameters<typeof sharedText>[0];
    return sharedText(key) || sharedText("sharing.event0");
  };
  return (
    <AgentAppPage title={title()}>
      <If when={props.view === "overview"}>
        <StatGrid>
          <Each
            of={[
              {
                label: sharedText("sharing.withMe"),
                value: stats().peopleWithMe,
                detail: sharedText("sharing.peopleChats")
                  .replace("{people}", String(stats().peopleWithMe))
                  .replace("{chats}", String(stats().conversationsWithMe)),
              },
              {
                label: sharedText("sharing.byMe"),
                value: stats().peopleByMe,
                detail: sharedText("sharing.peopleChats")
                  .replace("{people}", String(stats().peopleByMe))
                  .replace("{chats}", String(stats().conversationsByMe)),
              },
              { label: sharedText("sharing.activeNow"), value: stats().activeNow },
              { label: sharedText("sharing.conversations"), value: stats().conversationsByMe },
              { label: sharedText("sharing.pendingLinks"), value: stats().pendingLinks },
              { label: sharedText("sharing.expiringSoon"), value: stats().expiringSoon },
            ]}
          >
            {(stat) => (
              <Stat>
                <StatLabel>{stat().label}</StatLabel>
                <StatValue>{String(stat().value)}</StatValue>
                <If when={"detail" in stat() && stat().detail}>
                  <StatDetail>{"detail" in stat() ? stat().detail : ""}</StatDetail>
                </If>
              </Stat>
            )}
          </Each>
        </StatGrid>
        <Card>
          <CardHeader>
            <CardTitle>{sharedText("sharing.guestActivity")}</CardTitle>
          </CardHeader>
          <CardContent>
            <ChartContainer
              class="aspect-auto flex-col"
              accessibilityLabel={sharedText("sharing.guestActivity")}
              config={[
                { key: "turns", label: sharedText("sharing.turns"), color: "chart-1" },
                { key: "views", label: sharedText("sharing.views"), color: "chart-2" },
              ]}
            >
              <ChartPlot
                data={activity().days}
                xScale={{ type: "band", paddingInner: 0.8 }}
                yScale={{ type: "linear", domain: [0, chartTop()] }}
                class="h-48 mb-6 ml-12"
                accessibilityLabel={sharedText("sharing.guestActivity")}
              >
                <ChartGrid x={[]} y={[0, chartTop() / 2, chartTop()]} />
                <ChartBar dataKey="turns" stack="activity" />
                <ChartBar dataKey="views" stack="activity" />
                <ChartAxis
                  placement="bottom"
                  tickValues={[0, 7, 14, 21, 29]}
                  format={(value) =>
                    new Date(activity().days[Math.round(value)]!.day).toLocaleDateString("en", {
                      month: "short",
                      day: "numeric",
                    })
                  }
                />
                <ChartAxis
                  placement="left"
                  tickValues={[
                    0,
                    Math.max(1, ...activity().days.map((day) => day.turns + day.views)),
                  ]}
                  format={(value) => String(value)}
                />
              </ChartPlot>
              <ChartLegendContent />
            </ChartContainer>
          </CardContent>
        </Card>
        <AgentAppProjectSection title={sharedText("sharing.guests")}>
          <If when={!activity().people.length}>
            <Text size="sm" tone="muted">
              {sharedText("sharing.noPeople")}
            </Text>
          </If>
          <ItemGroup>
            <Each of={activity().people} key={(guest) => guest.id}>
              {(guest) => (
                <Item
                  pressable={!!props.onOpenPerson}
                  size="compact"
                  onPress={props.onOpenPerson ? () => props.onOpenPerson?.(guest().id) : undefined}
                >
                  <ItemMedia variant="icon">
                    <StatusMark
                      tone={guest().online ? "success" : "neutral"}
                      label={sharedText(guest().online ? "share.active" : "share.lastSeen")}
                    />
                  </ItemMedia>
                  <ItemContent>
                    <ItemTitle>
                      <View class="flex-row items-center gap-1 self-start">
                        <Text size="sm" class="shrink-0">
                          {guest().name || sharedText("share.guest")}
                        </Text>
                        <If when={guest().anonymous}>
                          <Badge variant="outline">{sharedText("guest.anonymous")}</Badge>
                        </If>
                      </View>
                    </ItemTitle>
                  </ItemContent>
                  <ItemMeta>
                    <Text size="xs" tone="muted">
                      {sharedText("sharing.sent")
                        .replace("{n}", String(guest().turns))
                        .replace("{views}", String(guest().views))}{" "}
                      ·{" "}
                      {guest().online
                        ? sharedText("share.active")
                        : guest().last
                          ? lastSeen(guest().last)
                          : sharedText("sharing.unknown")}
                    </Text>
                  </ItemMeta>
                </Item>
              )}
            </Each>
          </ItemGroup>
        </AgentAppProjectSection>
      </If>
      <If when={props.view === "by-me"}>
        <If when={!props.outgoing.length}>
          <Text size="sm" tone="muted">
            {sharedText("share.empty")}
          </Text>
        </If>
        <View class="w-full" onLayout={({ bounds }) => width.set(bounds.size.width)}>
          <If
            when={tabular()}
            else={
              <ItemGroup>
                <Each
                  of={props.outgoing.toSorted((a, b) => Number(b.row.createdMs - a.row.createdMs))}
                >
                  {(share) => (
                    <Item
                      pressable={!!props.onOpenSession}
                      size="compact"
                      onPress={
                        props.onOpenSession
                          ? () => props.onOpenSession?.(share().node, share().row.session)
                          : undefined
                      }
                    >
                      <ItemContent>
                        <ItemTitle text={share().row.granteeName || sharedText("share.link")} />
                        <ItemDescription>
                          {share().row.title || share().row.session}
                        </ItemDescription>
                        <ItemDescription>
                          {levelLabel(share().row.level)} ·{" "}
                          {sharedText(
                            share().row.scope?.kind.case === "from"
                              ? "guest.from"
                              : share().row.scope?.kind.case === "snapshot"
                                ? "share.snapshot"
                                : "guest.whole",
                          )}{" "}
                          ·{" "}
                          {expires(
                            share().row.state === ShareState.PENDING
                              ? share().row.redeemByMs
                              : share().row.expiresMs,
                          )}
                        </ItemDescription>
                      </ItemContent>
                      <ItemMeta>
                        <Text size="xs" tone="muted">
                          {share().row.state === ShareState.ACTIVE
                            ? sharedText("share.active")
                            : share().row.state === ShareState.REVOKED
                              ? sharedText("share.revoked")
                              : share().row.state === ShareState.EXPIRED
                                ? sharedText("share.expired")
                                : sharedText("share.pending")}
                        </Text>
                      </ItemMeta>
                      <If
                        when={
                          props.onRevoke &&
                          (share().row.state === ShareState.ACTIVE ||
                            share().row.state === ShareState.PENDING)
                        }
                      >
                        <ItemActions>
                          <Button
                            variant="ghost"
                            size="sm"
                            disabled={
                              props.busy ||
                              props.pendingActions?.has(`revoke:${shareHex(share().row.id)}`)
                            }
                            onPress={() => props.onRevoke?.(share().node, share().row.id)}
                          >
                            {sharedText("share.revoke")}
                          </Button>
                        </ItemActions>
                      </If>
                    </Item>
                  )}
                </Each>
              </ItemGroup>
            }
          >
            <SharingOutgoingTable
              shares={props.outgoing}
              busy={props.busy}
              pendingActions={props.pendingActions}
              onOpenSession={props.onOpenSession}
              onRevoke={props.onRevoke}
            />
          </If>
        </View>
      </If>
      <If when={props.view === "with-me"}>
        <If when={props.onPasteInvite}>
          <Button variant="outline" onPress={props.onPasteInvite}>
            {sharedText("guest.paste")}
          </Button>
        </If>
        <If when={!props.incoming.length}>
          <Text size="sm" tone="muted">
            {sharedText("sharing.noIncoming")}
          </Text>
        </If>
        <ItemGroup>
          <Each of={props.incoming} key={(entry) => entry.id}>
            {(entry) => (
              <Item
                pressable={!!props.onOpenShared}
                size="compact"
                onPress={props.onOpenShared ? () => props.onOpenShared?.(entry().id) : undefined}
              >
                <ItemContent>
                  <ItemTitle
                    text={entry().shared.grant?.title || entry().shared.grant?.session || ""}
                  />
                  <ItemDescription>
                    {entry().shared.grant?.sharer || sharedText("share.guest")} ·{" "}
                    {levelLabel(entry().shared.grant?.level ?? ShareLevel.VIEW)} ·{" "}
                    {expires(entry().shared.grant?.expiresMs ?? 0n)}
                  </ItemDescription>
                </ItemContent>
                <If when={props.onRemoveShared}>
                  <ItemActions>
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={props.busy || props.pendingActions?.has(`remove:${entry().id}`)}
                      onPress={() => props.onRemoveShared?.(entry().id, entry().nodes)}
                    >
                      {sharedText("queue.remove")}
                    </Button>
                  </ItemActions>
                </If>
              </Item>
            )}
          </Each>
        </ItemGroup>
      </If>
      <If when={props.view === "reviews"}>
        <If when={!props.reviews.length}>
          <Empty>
            <EmptyHeader>
              <EmptyTitle>{sharedText("sharing.noReviews")}</EmptyTitle>
            </EmptyHeader>
          </Empty>
        </If>
        <Each of={props.reviews.toSorted((a, b) => Number(a.row.atMs - b.row.atMs))}>
          {(review) => (
            <View class="gap-2">
              <View class="flex-row">
                <Button
                  variant="link"
                  onPress={() => props.onOpenSession?.(review().node, review().row.session)}
                  disabled={!props.onOpenSession}
                >
                  {props.sessionTitle?.(review().node, review().row.session) ||
                    sharedText("session.untitled")}
                </Button>
              </View>
              <ReviewRequest
                review={review().row}
                {...props.reviewStates?.get(`${review().node}:${review().row.id}`)}
                onAnswer={
                  props.onReview
                    ? (allow) => props.onReview?.(review().node, review().row.id, allow)
                    : undefined
                }
                onCheck={
                  props.onCheckReview
                    ? () => props.onCheckReview?.(review().node, review().row.id)
                    : undefined
                }
              />
            </View>
          )}
        </Each>
      </If>
      <If when={props.view === "activity"}>
        <View class="flex-row flex-wrap gap-2">
          <WorkspaceChoice
            field
            class="flex-1 min-w-40"
            title={sharedText("sharing.allPeople")}
            value={person()}
            items={[{ value: "all", label: sharedText("sharing.allPeople") }, ...people()]}
            onValueChange={(v) => {
              person.set(v);
              page.set(0);
            }}
          />
          <WorkspaceChoice
            field
            class="flex-1 min-w-40"
            title={sharedText("sharing.allConversations")}
            value={conversation()}
            items={[
              { value: "all", label: sharedText("sharing.allConversations") },
              ...conversations(),
            ]}
            onValueChange={(v) => {
              conversation.set(v);
              page.set(0);
            }}
          />
          <WorkspaceChoice
            field
            class="flex-1 min-w-40"
            title={sharedText("sharing.allEvents")}
            value={kind()}
            items={[
              { value: "all", label: sharedText("sharing.allEvents") },
              ...Object.values(AuditKind)
                .filter((v): v is number => typeof v === "number" && v > 0)
                .map((v) => ({ value: String(v), label: eventName(v) })),
            ]}
            onValueChange={(v) => {
              kind.set(v);
              page.set(0);
            }}
          />
        </View>
        <If when={!filtered().length}>
          <Text size="sm" tone="muted">
            {sharedText("sharing.noActivity")}
          </Text>
        </If>
        <ItemGroup>
          <Each
            of={filtered().slice(currentPage() * 100, (currentPage() + 1) * 100)}
            key={(event) => `${event.node}:${event.row.id}`}
          >
            {(event) => (
              <Item size="compact">
                <ItemContent>
                  <View class="flex-row flex-wrap items-center gap-1">
                    <If
                      when={props.onOpenPerson && event().row.guest}
                      else={
                        <Text size="sm" weight="medium">
                          {event().row.guest?.name || sharedText("share.guest")}
                        </Text>
                      }
                    >
                      <Button
                        variant="link"
                        size="sm"
                        testID={`activity-person:${event().row.id}`}
                        onPress={() => {
                          const guest = event().row.guest;
                          if (guest) props.onOpenPerson?.(guestPersonKey(event().node, guest));
                        }}
                      >
                        {event().row.guest?.name || sharedText("share.guest")}
                      </Button>
                    </If>
                    <If when={event().row.guest?.anonymous}>
                      <Badge variant="outline">{sharedText("guest.anonymous")}</Badge>
                    </If>
                    <Text size="sm">{eventName(event().row.kind)}</Text>
                  </View>
                  <If when={event().row.session}>
                    <View class="flex-row">
                      <Button
                        variant="link"
                        size="sm"
                        testID={`activity-session:${event().row.id}`}
                        disabled={!props.onOpenSession}
                        onPress={() => props.onOpenSession?.(event().node, event().row.session)}
                      >
                        {props.sessionTitle?.(event().node, event().row.session) ||
                          sharedText("session.untitled")}
                      </Button>
                    </View>
                  </If>
                  <If when={event().row.path || event().row.reason}>
                    <ItemDescription>
                      {[event().row.path, event().row.reason].filter(Boolean).join(" · ")}
                    </ItemDescription>
                  </If>
                </ItemContent>
                <ItemMeta>
                  <Text size="xs" tone="muted">
                    {pairExpiryTime(Number(event().row.atMs), props.now, currentLanguage())}
                  </Text>
                </ItemMeta>
              </Item>
            )}
          </Each>
        </ItemGroup>
        <If when={filtered().length > 100}>
          <View class="flex-row gap-2">
            <Button
              variant="outline"
              disabled={currentPage() === 0}
              onPress={() => page.set(currentPage() - 1)}
            >
              {sharedText("request.previous")}
            </Button>
            <Button
              variant="outline"
              disabled={(currentPage() + 1) * 100 >= filtered().length}
              onPress={() => page.set(currentPage() + 1)}
            >
              {sharedText("request.next")}
            </Button>
          </View>
        </If>
      </If>
    </AgentAppPage>
  );
}
