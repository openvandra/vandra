import { create } from "@bufbuild/protobuf";
import { SessionSchema } from "@vandra/app";
import {
  AgentApp,
  AgentAppHeader,
  AgentAppSidebar,
  type AppConversation,
  DropdownMenuItem,
  FoldProvider,
  Text,
} from "agentui/native";
import { mount, platform, Storage, setColorScheme, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { sidebarNavigation } from "./src/client/sidebar-navigation.ts";
import { AgentMark } from "./src/views/AgentMark.tsx";

const names = [
  "Station map",
  "Check timetable",
  "Route planner",
  "Walking directions",
  "Fare zones",
  "Accessibility review",
  "Service alerts",
  "Transfer times",
  "Offline maps",
  "Bike parking",
  "Trip history",
  "Saved places",
  "Arrival reminders",
];

const parent = "fausukzmfuxc6mbrgiztinjwg4";
function newChildren() {
  const cwd = "/synthetic";
  const sessions = [
    create(SessionSchema, { id: parent, cwd, title: "Parent" }),
    ...["one", "two", "done-a", "done-b"].map((id) =>
      create(SessionSchema, {
        id,
        title: id,
        cwd,
        stoppedMs: id.startsWith("done") ? 1n : 0n,
        parent: `vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/${parent}/sessions/${parent}`,
      }),
    ),
  ];
  return sidebarNavigation(
    [
      {
        key: "local",
        resource: "28292a2b2c2d2e2f3031323334353637",
        name: "Synthetic",
        sessions,
        projects: [],
        requests: [],
      },
    ],
    "local",
  ).projects;
}

function outline(deep: boolean): AppConversation[] {
  return [
    {
      id: "lead",
      title: "Transit guide for the autumn schedule",
      drawnIcon: true,
      children: names.map((title, i) => ({
        id: `worker-${i}`,
        title,
        drawnIcon: true,
        status: i === 1 ? "running" : undefined,
        children: Array.from({ length: 1 + ((i + 1) % 6) }, (_, j) => ({
          id: `task-${i}-${j}`,
          title: [
            "Review draft",
            "Check links",
            "Update labels",
            "Export",
            "Check layout",
            "Proofread",
          ][j]!,
          drawnIcon: true,
          status: deep && i === 2 && j === 0 ? "waiting" : undefined,
        })),
      })),
    },
    { id: "schedule", title: "Weekend service", drawnIcon: true },
    { id: "tickets", title: "Ticket options", drawnIcon: true },
  ];
}

mount(() => {
  const settings = signal<{
    fresh: boolean;
    deep: boolean;
    narrow: boolean;
    folds: Record<string, boolean>;
  }>();
  void Promise.all(["scene", "folds", "scheme"].map((key) => Storage.getItem(key))).then(
    ([scene, folds, scheme]) => {
      if (scheme === "light" || scheme === "dark") setColorScheme(scheme);
      settings.set({
        fresh: scene === "fresh",
        deep: scene === "waiting" || scene === "narrow",
        narrow: scene === "narrow",
        folds: JSON.parse(folds || "{}"),
      });
    },
  );
  const body = () => (
    <View class="flex-1 min-h-0 bg-background">
      <If when={settings()}>
        <FoldProvider
          defaultValue={settings()!.folds}
          onValueChange={({ value }) => void Storage.setItem("folds", JSON.stringify(value))}
        >
          <AgentApp
            idiom={platform.idiom}
            defaultSidebarWidth={settings()!.narrow ? 216 : 320}
            minMainWidthBesideSidebar={432}
            minTouchMainWidth={368}
            sidebar={() => (
              <AgentAppSidebar
                layout="tree"
                compactChildren
                defaultProjectsOpen
                searchable
                addable
                newConversations
                current={{ conversation: settings()!.fresh ? parent : "worker-0" }}
                projects={
                  settings()!.fresh
                    ? newChildren()
                    : [
                        {
                          id: "atlas",
                          path: "~/code/atlas",
                          conversations: outline(settings()!.deep),
                        },
                      ]
                }
                renderIcon={({ id }) => (
                  <AgentMark
                    id={id.startsWith("worker") ? "codex" : "claude"}
                    class="size-4 tint-muted-foreground shrink-0"
                  />
                )}
                conversationMenu={() => <DropdownMenuItem>Rename</DropdownMenuItem>}
                onSelect={({ target }) =>
                  void Storage.setItem("selected", target.conversation ?? "")
                }
              />
            )}
          >
            <AgentAppHeader title="Station map" />
            <View class="flex-1 bg-background p-6 gap-3">
              <Text>Map review</Text>
              <Text class="text-muted-foreground">
                Check the station exits and step-free routes before publishing.
              </Text>
            </View>
          </AgentApp>
        </FoldProvider>
      </If>
    </View>
  );
  if (platform.os === "macos") {
    return (
      <Window id="folds" title="Transit guide">
        {body()}
      </Window>
    );
  }
  return body();
});
