import { Command, CommandDialog, Icon, Text } from "agentui/native";
import { cleanup, computed, effect, signal, View } from "nsh";
import type { NativeClient, Snapshot } from "./client/client.ts";
import { reuse } from "./client/reuse.ts";
import { type SearchProject, searchMachines, workspaceFound } from "./client/search-choices.ts";
import { AgentMark } from "./views/AgentMark.tsx";
import { sharedText, t } from "./views/messages.ts";

type Choice =
  | { id: string; label: string; group?: string; kind: "path"; path: string }
  | { id: string; label: string; group?: string; kind: "project"; row: SearchProject }
  | { id: string; label: string; group?: string; kind: "conversation"; node: string; agent: string }
  | { id: string; label: string; group?: string; kind: "more" }
  | { id: string; label: string; group?: string; kind: "messages"; text: string };

// WorkspaceSearch finds a project or a conversation on any machine, by
// machine, a folder to add on the machine in view, or opens the search of
// every message.
export function WorkspaceSearch(props: {
  client: NativeClient;
  state: Snapshot;
  query: string;
  onQuery: (query: string) => void;
  onClose: () => void;
  // onProject opens a project's page, adding one known only from history.
  onProject: (row: SearchProject) => void;
  onConversation: (node: string, id: string) => void;
  onAddPath: (path: string) => void;
  onMessages: (text: string) => void;
}) {
  const history = signal(props.client.machineSearch.history);
  cleanup(props.client.machineSearch.watch(history.set));
  cleanup(props.client.machineSearch.hold());
  const machines = computed(() => searchMachines(props.state, history()));
  const results = computed((previous: ReturnType<typeof workspaceFound> | undefined) =>
    workspaceFound(machines(), props.state.nodeId, props.query, t("session.untitled"), previous),
  );
  const limit = signal(40);
  effect(() => {
    props.query;
    limit.set(40);
  });
  const choices = computed((previous: Choice[] | undefined): Choice[] => {
    const here = props.state.nodeId;
    const found = results();
    const names = new Map(machines().map((m) => [m.key, m.name]));
    const text = props.query.trim();
    const items: Choice[] = [
      ...(found.path
        ? [
            {
              id: "path",
              kind: "path" as const,
              path: found.path,
              label: sharedText("search.addFolder").replace("{path}", found.path),
            },
          ]
        : []),
      ...found.machines.flatMap((m) => {
        // One machine's needs no name; several are told apart.
        const group =
          found.machines.length > 1 || m.node !== here ? names.get(m.node) || "Node" : undefined;
        return [
          ...m.projects.slice(0, limit()).map((row) => ({
            id: `project:${row.id}`,
            kind: "project" as const,
            row,
            label: row.hint ? `${row.name} ${row.hint}` : row.name,
            group,
          })),
          ...m.conversations.slice(0, limit()).map(({ id, session }) => ({
            id: `conversation:${id}`,
            kind: "conversation" as const,
            node: m.node,
            agent: session.agent,
            label: session.title || t("session.untitled"),
            group,
          })),
        ];
      }),
      ...(found.machines.some(
        (m) => m.projects.length > limit() || m.conversations.length > limit(),
      )
        ? [{ id: "more", kind: "more" as const, label: "Show more results" }]
        : []),
      ...(text
        ? [
            {
              id: "messages",
              kind: "messages" as const,
              text,
              label: sharedText("search.inMessages").replace("{text}", text),
            },
          ]
        : []),
    ];
    const prior = new Map(previous?.map((c) => [c.id, c]));
    return items.map((item) => reuse(prior.get(item.id), item));
  });
  const byId = computed(() => new Map(choices().map((c) => [c.id, c])));
  return (
    <CommandDialog
      open
      size="wide"
      title={sharedText("search.title")}
      description={sharedText("search.dialog")}
      onOpenChange={(event) => {
        if (!event.open) props.onClose();
      }}
    >
      <Command
        testID="workspace-search"
        autoFocus
        query={props.query}
        onQueryChange={(event) => props.onQuery(event.query.slice(0, 256))}
        onCancel={props.onClose}
        filterable={false}
        placeholder={sharedText("search.dialog")}
        searchAccessibilityLabel={sharedText("search.dialog")}
        emptyLabel={sharedText("search.nothing")}
        items={choices()}
        onSelect={(event) => {
          const choice = byId().get(event.id);
          if (!choice) return;
          if (choice.kind === "more") {
            limit.set(limit() + 40);
            return;
          }
          props.onClose();
          if (choice.kind === "path") props.onAddPath(choice.path);
          else if (choice.kind === "project") props.onProject(choice.row);
          else if (choice.kind === "conversation")
            props.onConversation(
              choice.node,
              choice.id.slice(`conversation:${choice.node}:`.length),
            );
          else props.onMessages(choice.text);
        }}
        renderItem={(item) => {
          const choice = byId().get(item.id);
          return (
            <View class="flex-row items-center gap-2 flex-1">
              <If
                when={choice?.kind === "conversation"}
                else={
                  <Icon
                    name={
                      choice?.kind === "path"
                        ? "FolderAdd"
                        : choice?.kind === "messages"
                          ? "Search01"
                          : "Folder01"
                    }
                  />
                }
              >
                <AgentMark id={choice?.kind === "conversation" ? choice.agent : ""} />
              </If>
              <If
                when={choice?.kind === "project" && choice.row.hint}
                else={<Text class="flex-1 min-w-0 truncate">{item.label}</Text>}
              >
                <Text class="min-w-0 shrink truncate">
                  {choice?.kind === "project" ? choice.row.name : ""}
                </Text>
                <Text tone="muted" class="flex-1 min-w-0 truncate">
                  {choice?.kind === "project" ? (choice.row.hint ?? "") : ""}
                </Text>
              </If>
            </View>
          );
        }}
      />
    </CommandDialog>
  );
}
