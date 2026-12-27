import { type AuditEvent, AuditKind, type Share, ShareState } from "@vandra/app";
import {
  AgentAppPage,
  AgentAppProjectSection,
  Button,
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemTitle,
  Stat,
  StatGrid,
  StatLabel,
  StatValue,
  Text,
} from "agentui/native";
import { signal, View } from "nsh";
import { sharedText } from "./messages.ts";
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

export function SharingPersonPage(props: {
  person: string;
  name: string;
  outgoing: Located<Share>[];
  incoming: SharedRow[];
  audit: Located<AuditEvent>[];
  now: number;
  busy?: boolean;
  onOpenSession?: (node: string, id: string) => void;
  onOpenShared?: (id: string) => void;
  onRevoke?: (node: string, id: Uint8Array) => void;
  onRemoveShared?: (id: string, nodes: string[]) => void;
  onRevokeAll?: (person: string) => void;
}) {
  const mine = () =>
    props.outgoing.filter(({ node, row }) => sharePersonKey(node, row) === props.person);
  const theirs = () =>
    props.incoming.filter(
      (entry) => entry.shared.reach && shareHex(entry.shared.reach.network) === props.person,
    );
  const stats = () => sharingStats(mine(), theirs(), props.now);
  const last = () => Math.max(0, ...mine().map(({ row }) => Number(row.lastSeenMs)));
  const turns = () =>
    props.audit.filter(
      ({ node, row }) =>
        row.guest &&
        guestPersonKey(node, row.guest) === props.person &&
        row.kind === AuditKind.GUEST_SENT &&
        Number(row.atMs) >= guestActivity([], [], props.now).days[0]!.day,
    ).length;
  const page = signal(0);
  const events = () => filterAudit(props.audit, props.outgoing, { person: props.person });
  const currentPage = () => Math.min(page(), Math.max(0, Math.ceil(events().length / 100) - 1));
  return (
    <AgentAppPage
      title={props.name || sharedText("share.guest")}
      actions={
        <If
          when={
            props.onRevokeAll &&
            mine().some(
              ({ row }) => row.state === ShareState.ACTIVE || row.state === ShareState.PENDING,
            )
          }
        >
          <Button
            variant="outline"
            disabled={props.busy}
            onPress={() => props.onRevokeAll?.(props.person)}
          >
            {sharedText("share.revokeAll")}
          </Button>
        </If>
      }
    >
      <StatGrid>
        <If when={!props.person.startsWith("share:")}>
          <Stat>
            <StatLabel>{sharedText("sharing.withMe")}</StatLabel>
            <StatValue>{String(stats().conversationsWithMe)}</StatValue>
          </Stat>
        </If>
        <Stat>
          <StatLabel>{sharedText("sharing.byMe")}</StatLabel>
          <StatValue>{String(stats().conversationsByMe)}</StatValue>
        </Stat>
        <Stat>
          <StatLabel>{sharedText("sharing.turns")}</StatLabel>
          <StatValue>{String(turns())}</StatValue>
        </Stat>
        <Stat>
          <StatLabel>{sharedText("share.lastSeen")}</StatLabel>
          <StatValue>
            {stats().activeNow > 0
              ? sharedText("share.active")
              : last() > 0
                ? new Date(last()).toLocaleDateString()
                : sharedText("sharing.unknown")}
          </StatValue>
        </Stat>
      </StatGrid>
      <If when={!props.person.startsWith("share:")}>
        <AgentAppProjectSection title={sharedText("sharing.withMe")}>
          <If when={!theirs().length}>
            <Text tone="muted" size="sm">
              {sharedText("sharing.noIncoming")}
            </Text>
          </If>
          <ItemGroup>
            <Each of={theirs()} key={(entry) => entry.id}>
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
                  </ItemContent>
                  <If when={props.onRemoveShared}>
                    <ItemActions>
                      <Button
                        variant="ghost"
                        size="sm"
                        disabled={props.busy}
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
        </AgentAppProjectSection>
      </If>
      <AgentAppProjectSection title={sharedText("sharing.byMe")}>
        <If when={!mine().length}>
          <Text tone="muted" size="sm">
            {sharedText("share.empty")}
          </Text>
        </If>
        <ItemGroup>
          <Each of={mine()}>
            {(entry) => (
              <Item
                pressable={!!props.onOpenSession}
                size="compact"
                onPress={
                  props.onOpenSession
                    ? () => props.onOpenSession?.(entry().node, entry().row.session)
                    : undefined
                }
              >
                <ItemContent>
                  <ItemTitle text={entry().row.title || entry().row.session} />
                </ItemContent>
                <If
                  when={
                    props.onRevoke &&
                    (entry().row.state === ShareState.ACTIVE ||
                      entry().row.state === ShareState.PENDING)
                  }
                >
                  <ItemActions>
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={props.busy}
                      onPress={() => props.onRevoke?.(entry().node, entry().row.id)}
                    >
                      {sharedText("share.revoke")}
                    </Button>
                  </ItemActions>
                </If>
              </Item>
            )}
          </Each>
        </ItemGroup>
      </AgentAppProjectSection>
      <AgentAppProjectSection title={sharedText("sharing.activity")}>
        <ItemGroup>
          <Each
            of={events().slice(currentPage() * 100, (currentPage() + 1) * 100)}
            key={(entry) => `${entry.node}:${entry.row.id}`}
          >
            {(entry) => (
              <Item
                pressable={!!(props.onOpenSession && entry().row.session)}
                size="compact"
                onPress={
                  props.onOpenSession && entry().row.session
                    ? () => props.onOpenSession?.(entry().node, entry().row.session)
                    : undefined
                }
              >
                <ItemContent>
                  <ItemTitle>
                    {sharedText(
                      `sharing.event${entry().row.kind}` as Parameters<typeof sharedText>[0],
                    )}
                  </ItemTitle>
                  <ItemDescription>
                    {new Date(Number(entry().row.atMs)).toLocaleString()}
                  </ItemDescription>
                </ItemContent>
              </Item>
            )}
          </Each>
        </ItemGroup>
        <If when={events().length > 100}>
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
              disabled={(currentPage() + 1) * 100 >= events().length}
              onPress={() => page.set(currentPage() + 1)}
            >
              {sharedText("request.next")}
            </Button>
          </View>
        </If>
        <If when={!events().length}>
          <Text tone="muted" size="sm">
            {sharedText("sharing.noActivity")}
          </Text>
        </If>
      </AgentAppProjectSection>
    </AgentAppPage>
  );
}
