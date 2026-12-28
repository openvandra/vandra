import {
  ConversationStatusMark,
  Item,
  ItemContent,
  ItemGroup,
  ItemMedia,
  ItemMeta,
  ItemTitle,
  statusLabels,
  Text,
} from "agentui/native";
import { effect, signal, View } from "nsh";
import { compactControls } from "../client/device-os.ts";
import type { NodeHomeIndex } from "../client/node-home.ts";
import { relative } from "../shared/relativeTime.ts";
import { AgentMark } from "./AgentMark.tsx";
import { type ConversationRow, costLabel } from "./conversationRows.ts";
import { t } from "./messages.ts";

// ConversationLines lists conversations as web's machine page does: the
// agent's mark, the title, where it is, its branch, cost and when it was
// last active in columns lined up across the rows, its status at the end.
// A phone has no room for columns: the facts follow the title on a line.
export function ConversationLines(props: {
  rows: readonly ConversationRow[];
  now: number;
  place?: (row: ConversationRow) => string;
  onSelect: (session: string) => void;
}) {
  const phone = compactControls();
  const hasStatus = () => props.rows.some((row) => row.status);
  const facts = (row: ConversationRow) => [
    ...(props.place ? [props.place(row)] : []),
    row.session.branch || null,
    costLabel(row),
    relative(row.active, props.now),
  ];
  return (
    <ItemGroup size="compact" columns={phone ? undefined : props.place ? 4 : 3}>
      <Each of={props.rows} key={(row) => row.session.id}>
        {(row) => (
          <Item
            pressable
            size="compact"
            testID={`conversation-row:${row().session.id}`}
            label={row().session.title || t("session.untitled")}
            onPress={() => props.onSelect(row().session.id)}
          >
            <ItemMedia variant="icon" class={phone ? "self-start mt-2.5" : undefined}>
              <AgentMark id={row().session.agent} />
            </ItemMedia>
            <ItemContent class={phone ? "py-2" : undefined}>
              <ItemTitle text={row().session.title || t("session.untitled")} />
              <If when={phone}>
                <Text size="xs" tone="muted">
                  {facts(row()).filter(Boolean).join(" · ")}
                </Text>
              </If>
            </ItemContent>
            <If when={!phone}>
              <Each of={facts(row())}>
                {(fact, index) => (
                  <ItemMeta align={index() < (props.place ? 2 : 1) ? "start" : "end"}>
                    {fact() ?? ""}
                  </ItemMeta>
                )}
              </Each>
            </If>
            <If when={hasStatus()}>
              <View class="w-4 shrink-0 items-center">
                <ConversationStatusMark status={row().status} label={statusLabels[row().status!]} />
              </View>
            </If>
          </Item>
        )}
      </Each>
    </ItemGroup>
  );
}

function IndexedConversationLine(props: {
  id: string;
  index: NodeHomeIndex;
  now: number;
  showStatus: boolean;
  place?: (row: ConversationRow) => string;
  onSelect: (session: string) => void;
}) {
  const initial = props.index.row(props.id);
  if (!initial) return null;
  const phone = compactControls();
  const row = signal<ConversationRow>(initial);
  effect(() =>
    props.index.watchRow(
      props.id,
      (next) => {
        if (next) row.set(next);
      },
      true,
    ),
  );
  const facts = (entry: ConversationRow) => [
    ...(props.place ? [props.place(entry)] : []),
    entry.session.branch || null,
    costLabel(entry),
    relative(entry.active, props.now),
  ];
  return (
    <Item
      pressable
      size="compact"
      testID={`conversation-row:${props.id}`}
      label={row().session.title || t("session.untitled")}
      onPress={() => props.onSelect(props.id)}
    >
      <ItemMedia variant="icon" class={phone ? "self-start mt-2.5" : undefined}>
        <AgentMark id={row().session.agent} />
      </ItemMedia>
      <ItemContent class={phone ? "py-2" : undefined}>
        <ItemTitle text={row().session.title || t("session.untitled")} />
        <If when={phone}>
          <Text size="xs" tone="muted">
            {facts(row()).filter(Boolean).join(" · ")}
          </Text>
        </If>
      </ItemContent>
      <If when={!phone}>
        <Each of={facts(row())}>
          {(fact, index) => (
            <ItemMeta align={index() < (props.place ? 2 : 1) ? "start" : "end"}>
              {fact() ?? ""}
            </ItemMeta>
          )}
        </Each>
      </If>
      <If when={props.showStatus}>
        <View class="w-4 shrink-0 items-center">
          <If when={Boolean(row().status)}>
            <ConversationStatusMark status={row().status} label={statusLabels[row().status!]} />
          </If>
        </View>
      </If>
    </Item>
  );
}

/**
 * Fine-grained conversation list: renders by stable id array and subscribes
 * each row solely to its own NodeHomeIndex row channel.
 */
export function IndexedConversationLines(props: {
  ids: readonly string[];
  index: NodeHomeIndex;
  nodeKey: string;
  now: number;
  showStatus: boolean;
  place?: (row: ConversationRow) => string;
  onSelect: (session: string) => void;
}) {
  const phone = compactControls();
  return (
    <ItemGroup size="compact" columns={phone ? undefined : props.place ? 4 : 3}>
      <Each of={props.ids} key={(id) => `${props.nodeKey}:${id}`}>
        {(id) => (
          <IndexedConversationLine
            id={id()}
            index={props.index}
            now={props.now}
            showStatus={props.showStatus}
            place={props.place}
            onSelect={props.onSelect}
          />
        )}
      </Each>
    </ItemGroup>
  );
}
