import type { Request, Session, SessionUsage } from "@vandra/app";
import { AgentAppConversationList, Button, Text } from "agentui/native";
import { computed, signal, View } from "nsh";
import { reuse } from "../client/reuse.ts";
import { AgentMark } from "./AgentMark.tsx";
import {
  type ConversationGroup,
  conversationGroups,
  conversationRows,
  costLabel,
  relativeActivity,
} from "./conversationRows.ts";
import { t } from "./messages.ts";

export function ConversationRows(props: {
  sessions: Session[];
  requests: Request[];
  usage?: SessionUsage[];
  now?: number;
  showProject?: boolean;
  onSelect: (session: string) => void;
}) {
  const limit = signal(30);
  const now = () => props.now ?? Date.now();
  const groups = computed((previous: ConversationGroup[] | undefined) =>
    reuse(
      previous,
      conversationGroups(
        conversationRows(props.sessions, props.requests, props.usage ?? []),
        now(),
      ),
    ),
  );
  const agents = computed(() => new Map(props.sessions.map(({ id, agent }) => [id, agent])));
  return (
    <View class="gap-4">
      <If when={groups().length === 0}>
        <Text tone="muted" size="sm">
          {t("chats.noConversations")}
        </Text>
      </If>
      <Each of={groups()} key={(group) => group.key}>
        {(group) => (
          <View class="gap-1">
            <Text size="xs" tone="muted">
              {t(
                group().key === "now"
                  ? "project.attention"
                  : (`project.${group().key}` as
                      | "project.today"
                      | "project.yesterday"
                      | "project.earlier"),
              )}
            </Text>
            <AgentAppConversationList
              quiet
              density="compact"
              metaAlign={["start", "end", "end"]}
              conversations={group()
                .rows.slice(0, limit())
                .map((row) => ({
                  id: row.session.id,
                  title: row.session.title || t("session.untitled"),
                  status: row.status,
                  drawnIcon: true,
                  meta: [
                    ...(props.showProject
                      ? [
                          row.session.scratch || row.session.home
                            ? "No project"
                            : row.session.cwd.split(/[\\/]/).filter(Boolean).at(-1) || "No project",
                        ]
                      : []),
                    row.session.branch || null,
                    costLabel(row),
                    row.active ? relativeActivity(row.active, now()) : null,
                  ],
                }))}
              selectable
              renderIcon={({ id }) => <AgentMark id={agents().get(id) ?? ""} />}
              onSelect={({ target }) => {
                if (target.conversation) props.onSelect(target.conversation);
              }}
            />
          </View>
        )}
      </Each>
      <If when={groups().some((group) => group.rows.length > limit())}>
        <Button variant="ghost" onPress={() => limit.set(limit() + 30)}>
          Show more conversations
        </Button>
      </If>
    </View>
  );
}
