import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import {
  AgentSchema,
  ProjectSchema,
  type Session,
  SessionSchema,
  SessionState,
  type SessionUsage,
  SessionUsageSchema,
  TurnStatus,
} from "@vandra/app";
import { mount, Storage, Text, View } from "nsh";
import { Button } from "nsh/base";
import { NativeClient, type Snapshot } from "./src/client/client.ts";
import type { SidebarNode } from "./src/client/sidebar-catalog.ts";
import { NativeApp } from "./src/NativeApp.tsx";

// A synthetic Network at the scale where clicks used to stall: five machines,
// one with 22 projects and a few hundred conversations, seven of them running.
const now = Date.UTC(2026, 0, 15, 12);
const agents = ["claude", "codex", "pi"];
const machineNames = ["studio", "linux-box", "build-box", "laptop", "spare-box"];
const nodeKey = (index: number) => `node-${index}`;
const projectPath = (machine: number, project: number) =>
  `/work/sam/code/${machine ? `m${machine}-` : ""}app-${String(project).padStart(2, "0")}`;

function machine(index: number, projects: number, sessions: number, running: number) {
  const paths = Array.from({ length: projects }, (_, p) => projectPath(index, p));
  const list: Session[] = Array.from({ length: sessions }, (_, s) => {
    const live = s < running;
    return create(SessionSchema, {
      id: `${nodeKey(index)}-s${s}`,
      title: `Synthetic conversation ${s} about ${["routing", "builds", "tests", "docs"][s % 4]}`,
      agent: agents[s % agents.length],
      native: `${nodeKey(index)}-native-${s}`,
      state: live ? SessionState.RUNNING : SessionState.IDLE,
      createdMs: BigInt(now - s * 2_400_000),
      activeMs: BigInt(now - s * 1_800_000),
      cwd: s % 17 === 16 ? "/work/sam" : paths[s % paths.length]!,
      scratch: s % 17 === 16,
      branch: s % 3 ? `feature/topic-${s % 9}` : "main",
      lastTurn: s % 23 === 5 ? { status: TurnStatus.FAILED } : undefined,
    });
  });
  const usage: SessionUsage[] = list.map((session, s) =>
    create(SessionUsageSchema, {
      agent: session.agent,
      native: session.native,
      cwd: session.cwd,
      models: [{ model: "synthetic-model", cost: (s % 40) * 0.37 }],
      updatedMs: session.activeMs,
    }),
  );
  return {
    key: nodeKey(index),
    resource: `resource-${index}`,
    name: machineNames[index]!,
    projects: paths.map((path, p) =>
      create(ProjectSchema, { path, addedMs: BigInt(now - p * 86_400_000) }),
    ),
    sessions: list,
    usage,
  };
}

const local = machine(0, 22, 320, 7);
const others = [1, 2, 3, 4].map((index) => machine(index, 5, 40, index === 1 ? 2 : 0));

mount(() => {
  const client = new NativeClient();
  const listeners = new Set<(value: Snapshot) => void>();
  const publish = (change: Partial<Snapshot>) => {
    client.snapshot = { ...client.snapshot, ...change };
    for (const listener of listeners) listener(client.snapshot);
  };
  client.watch = (fn) => {
    listeners.add(fn);
    fn(client.snapshot);
    return () => listeners.delete(fn);
  };
  Object.assign(client.snapshot, {
    phase: "paired",
    networkName: "Synthetic",
    connected: true,
    nodeId: local.key,
    nodeResourceId: local.resource,
    nodeName: local.name,
    nodeOS: "macos",
    route: { kind: "direct" },
    rtt: 12,
    sessionsReady: true,
    topology: [local, ...others].map((entry) => ({
      id: entry.key,
      name: entry.name,
      os: "linux",
      connection: "connected",
    })),
    projects: local.projects,
    sessions: local.sessions,
    usage: local.usage,
    sidebarNodes: others.map(
      (entry): SidebarNode => ({
        key: entry.key,
        resource: entry.resource,
        name: entry.name,
        sessions: entry.sessions,
        projects: entry.projects,
        requests: [],
      }),
    ),
    agents: agents.map((id) => create(AgentSchema, { id, name: id })),
  });
  client.projectBranch = async (path) => (path.endsWith("0") ? "main" : "feature/topic");
  client.open = (id) => publish({ selected: id, items: [] });
  client.sendTo = async (id, text, _files = [], _steer = false, originNode?: string) => {
    if (originNode !== client.snapshot.nodeId)
      throw new Error(`Unexpected originNode: ${originNode} !== ${client.snapshot.nodeId}`);
    if (id !== client.snapshot.selected)
      throw new Error(`Unexpected originSession: ${id} !== ${client.snapshot.selected}`);
    await Storage.setItem("submission-origin", `${originNode}/${id}`);
    await Storage.setItem("submission", `${id}:${text}`);
  };
  client.selectNode = async () => {};
  client.watchUsage = () => {};
  // A live tick as the Node sends it while agents stream: the running
  // conversations' activity and cost move, and the snapshot is new.
  let tick = 0;
  const live = () => {
    tick++;
    const sessions = client.snapshot.sessions.map((session) =>
      session.state === SessionState.RUNNING
        ? { ...session, activeMs: BigInt(now + tick * 1000) }
        : session,
    );
    const usage = client.snapshot.usage.map((entry, index) =>
      index < 7
        ? {
            ...entry,
            models: [{ ...entry.models[0]!, cost: entry.models[0]!.cost + 0.01 }],
            updatedMs: BigInt(now + tick * 1000),
          }
        : entry,
    );
    publish({ sessions, usage });
  };
  // A tick that changes nothing the lists show, as most transcript and
  // mirror events do: only the snapshot object is new.
  const quiet = () => publish({ liveIds: [...client.snapshot.liveIds] });
  // A conversation finishes or starts again, which its sidebar row shows.
  const turn = () => {
    const sessions = client.snapshot.sessions.map((session) =>
      session.id === "node-0-s6"
        ? {
            ...session,
            state:
              session.state === SessionState.RUNNING ? SessionState.IDLE : SessionState.RUNNING,
          }
        : session,
    );
    publish({ sessions });
  };
  return (
    <View style={{ flex: 1 }}>
      <View style={{ flexDirection: "row", gap: 8, height: 24 }}>
        <Button testID="probe-first" onPress={() => client.open("node-0-s30")}>
          <Text>First</Text>
        </Button>
        <Button testID="probe-second" onPress={() => client.open("node-0-s31")}>
          <Text>Second</Text>
        </Button>
        <Button testID="probe-live" onPress={live}>
          <Text>Live tick</Text>
        </Button>
        <Button testID="probe-quiet" onPress={quiet}>
          <Text>Quiet tick</Text>
        </Button>
        <Button testID="probe-turn" onPress={turn}>
          <Text>Turn ends</Text>
        </Button>
      </View>
      <NativeApp client={client} />
    </View>
  );
});
