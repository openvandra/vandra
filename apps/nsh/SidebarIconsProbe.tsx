import { create } from "@bufbuild/protobuf";
import { ProjectSchema, SessionSchema, SessionState, sessionUri } from "@vandra/app";
import { AgentApp, AgentAppSidebar, Button, Text } from "agentui/native";
import { computed, mount, Storage, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { projectNames } from "./src/client/project-names.ts";
import { sidebarNavigation } from "./src/client/sidebar-navigation.ts";
import { AgentMark } from "./src/views/AgentMark.tsx";

const netBytes = new Uint8Array(32).fill(0x11);
const nodeAHex = "0102030405060708090a0b0c0d0e0f10";
const nodeBHex = "1112131415161718191a1b1c1d1e1f20";
const idClaude = "aaaaaaaaaaaaaaaaaaaaaaaaaa";
const idChild = "aaaaaaaaaaaaaaaaaaaaaaaaae";
const idCodex = "bbbbbbbbbbbbbbbbbbbbbbbbba";
const idPi = "ccccccccccccccccccccccccca";
const idAgy = "ddddddddddddddddddddddddda";
const idUnknown = "fffffffffffffffffffffffffa";
const idLoose = "eeeeeeeeeeeeeeeeeeeeeeeeea";
const parentUri = sessionUri(netBytes, nodeAHex, idClaude);

const fiveAgentSessions = [
  create(SessionSchema, {
    id: idClaude,
    title: "Checkout flow",
    agent: "claude",
    cwd: "/code/acme-web",
    createdMs: 600n,
  }),
  create(SessionSchema, {
    id: idChild,
    title: "Verify payment webhook",
    agent: "claude",
    cwd: "/code/acme-web",
    parent: parentUri,
    createdMs: 550n,
  }),
  create(SessionSchema, {
    id: idCodex,
    title: "SMS alerts",
    agent: "codex",
    cwd: "/code/acme-web",
    state: SessionState.RUNNING,
    createdMs: 500n,
  }),
  create(SessionSchema, {
    id: idPi,
    title: "Nightly digest",
    agent: "pi",
    cwd: "/code/acme-api",
    createdMs: 400n,
  }),
  create(SessionSchema, {
    id: idAgy,
    title: "Release notes",
    agent: "agy",
    cwd: "/code/acme-api",
    createdMs: 350n,
  }),
  create(SessionSchema, {
    id: idUnknown,
    title: "Custom bot task",
    agent: "custom-unknown",
    cwd: "/code/acme-api",
    createdMs: 300n,
  }),
  create(SessionSchema, {
    id: idLoose,
    title: "Quick check",
    agent: "codex",
    scratch: true,
    createdMs: 200n,
  }),
];

const sampleProjects = [
  create(ProjectSchema, { path: "/code/acme-web" }),
  create(ProjectSchema, { path: "/code/acme-api" }),
];

function makeScaleNodes() {
  const agents = ["claude", "codex", "agy", "pi", "custom-unknown"];
  const makeForNode = (prefix: string, count: number, projCount: number) => {
    const projects = Array.from({ length: projCount }, (_, p) =>
      create(ProjectSchema, { path: `/code/${prefix}-proj-${p}` }),
    );
    const sessions = Array.from({ length: count }, (_, i) =>
      create(SessionSchema, {
        id: `${prefix}-s-${i}`,
        title: `Session ${prefix} #${i}`,
        agent: agents[i % agents.length]!,
        cwd: `/code/${prefix}-proj-${i % projCount}`,
        createdMs: BigInt(10000 - i),
      }),
    );
    return { projects, sessions };
  };
  const a = makeForNode("a", 1850, 20);
  const b = makeForNode("b", 1850, 20);
  return [
    {
      key: "node-a",
      resource: nodeAHex,
      name: "mac-studio",
      sessions: a.sessions,
      projects: a.projects,
      requests: [],
    },
    {
      key: "node-b",
      resource: nodeBHex,
      name: "linux-box",
      sessions: b.sessions,
      projects: b.projects,
      requests: [],
    },
  ];
}

mount(() => {
  const mode = signal<string | null>(null);
  void Storage.getItem("mode").then((v) => mode.set(v || "agents"));
  const activeNode = signal<"node-a" | "node-b">("node-a");
  const iconRenders = signal(0);
  let rawIconRenders = 0;

  const scaleNodes = computed(() => (mode() === "scale" ? makeScaleNodes() : []));
  const sidebar = computed(() => {
    if (mode() === "scale") {
      return sidebarNavigation(scaleNodes(), activeNode());
    }
    return sidebarNavigation(
      [
        {
          key: "node-a",
          resource: nodeAHex,
          name: "mac-studio",
          sessions: fiveAgentSessions,
          projects: sampleProjects,
          requests: [],
        },
      ],
      "node-a",
    );
  });
  const sidebarAgents = computed(() => sidebar().agents);
  const sidebarProjects = computed(() => {
    const names = projectNames(sidebar().projects);
    return sidebar().projects.map((entry) => {
      const name = names.get(entry.id);
      return { ...entry, name: name?.name, hint: name?.hint };
    });
  });

  return (
    <Window id="sidebar-icons-probe" title="Sidebar icons probe">
      <View class="flex-1 min-h-0 bg-background">
        <If when={mode() !== null}>
          <AgentApp
            sidebar={() => (
              <AgentAppSidebar
                layout="tree"
                defaultProjectsOpen
                searchable
                addable
                newConversations
                projects={sidebarProjects()}
                conversations={sidebar().loose}
                renderIcon={({ id }) => {
                  rawIconRenders++;
                  const agent = sidebarAgents().get(id) ?? "";
                  return (
                    <View testID={`sidebar-agent-mark:${id}:${agent}`}>
                      <AgentMark id={agent} class="size-4 tint-muted-foreground shrink-0" />
                    </View>
                  );
                }}
              />
            )}
          >
            <View class="flex-1 bg-background p-4 gap-2">
              <If when={mode() === "scale"}>
                <View class="flex-row gap-2 items-center">
                  <Button
                    testID="switch-node"
                    size="sm"
                    onPress={() => activeNode.set(activeNode() === "node-a" ? "node-b" : "node-a")}
                  >
                    Switch node
                  </Button>
                  <Button
                    testID="read-renders"
                    size="sm"
                    variant="outline"
                    onPress={() => iconRenders.set(rawIconRenders)}
                  >
                    Read renders
                  </Button>
                  <Text testID="active-node" size="xs">
                    {`node:${activeNode()}`}
                  </Text>
                  <Text testID="icon-renders" size="xs">
                    {`iconRenders:${iconRenders()}`}
                  </Text>
                </View>
              </If>
            </View>
          </AgentApp>
        </If>
      </View>
    </Window>
  );
});
