import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import {
  AgentSchema,
  ProjectSchema,
  ProviderSchema,
  SessionSchema,
  SessionState,
  SessionUsageSchema,
  TurnStatus,
} from "@vandra/app";
import { mount, Storage } from "nsh";
import { NativeClient } from "./src/client/client.ts";
import { NativeApp } from "./src/NativeApp.tsx";

mount(() => {
  const client = new NativeClient();
  Object.assign(client.snapshot, {
    phase: "paired",
    networkName: "Synthetic",
    connected: true,
    nodeId: "synthetic-node",
    nodeName: "Development",
    nodeOS: "macos",
    route: { kind: "direct" },
    rtt: 12,
    topology: [
      { id: "synthetic-node", name: "Development", os: "macos", connection: "connected" },
      { id: "synthetic-offline", name: "Build", os: "linux", connection: "disconnected" },
    ],
    projects: [
      create(ProjectSchema, { path: "/synthetic/project", addedMs: BigInt(Date.now() - 86400000) }),
      create(ProjectSchema, { path: "/synthetic/website", addedMs: BigInt(Date.now() - 7200000) }),
      create(ProjectSchema, {
        path: "/synthetic/tools",
        addedMs: BigInt(Date.now() - 3 * 86400000),
      }),
    ],
    agents: [
      create(AgentSchema, {
        id: "fake",
        name: "Synthetic agent",
        ownOff: true,
        permissions: [
          { id: "auto", label: "Auto" },
          { id: "ask", label: "Ask" },
        ],
        providerDialects: ["openai.responses"],
      }),
    ],
  });
  client.snapshot.sessions = [
    create(SessionSchema, {
      id: "first",
      title: "Review the navigation",
      agent: "fake",
      state: SessionState.RUNNING,
      createdMs: BigInt(Date.now()),
      cwd: "/synthetic/project",
      branch: "feature/navigation",
      native: "first-native",
    }),
    create(SessionSchema, {
      id: "third",
      title: "Fix the website build",
      agent: "claude",
      state: SessionState.RUNNING,
      createdMs: BigInt(Date.now() - 60000),
      cwd: "/synthetic/website",
      native: "third-native",
    }),
    create(SessionSchema, {
      id: "fourth",
      title: "Check the release tooling",
      agent: "codex",
      createdMs: BigInt(Date.now() - 3600000),
      cwd: "/synthetic/tools",
      lastTurn: { status: TurnStatus.FAILED },
    }),
    create(SessionSchema, {
      id: "second",
      title: "Plan the next release",
      agent: "fake",
      scratch: true,
      createdMs: BigInt(Date.now() - 120000),
      cwd: "/synthetic/scratch",
    }),
  ];
  client.snapshot.usage = [
    create(SessionUsageSchema, {
      agent: "fake",
      native: "first-native",
      models: [{ model: "synthetic-model", cost: 3.27 }],
    }),
    create(SessionUsageSchema, {
      agent: "claude",
      native: "third-native",
      models: [{ model: "synthetic-model", cost: 0.44 }],
    }),
  ];
  client.projectBranch = async (path) => (path.endsWith("website") ? "main" : "feature/navigation");
  client.snapshot.providers = [
    create(ProviderSchema, {
      id: "synthetic-provider",
      name: "Synthetic provider",
      dialects: ["openai.responses"],
      models: { "openai.responses": { ids: ["synthetic-model"] } },
    }),
  ];
  client.creation.create = async (project, _agent, settings) => {
    await Storage.setItem("created-provider", settings?.provider ?? "");
    await Storage.setItem("created-project", JSON.stringify(project));
    return "synthetic-session";
  };
  client.sendTo = async (_id, text) => {
    await Storage.setItem("sent-message", text);
  };
  client.open = (id) => {
    void Storage.setItem("opened-session", id);
  };
  return <NativeApp client={client} />;
});
