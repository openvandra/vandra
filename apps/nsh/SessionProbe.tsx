import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import {
  AgentSchema,
  ProjectSchema,
  ProviderLimitsSchema,
  ProviderSchema,
  SessionSchema,
  SessionState,
  SessionUsageSchema,
  ToolKind,
} from "@vandra/app";
import { mount, Storage } from "nsh";
import { NativeClient } from "./src/client/client.ts";
import { NativeApp } from "./src/NativeApp.tsx";

mount(() => {
  const client = new NativeClient();
  Object.assign(client.snapshot, {
    phase: "paired",
    connected: true,
    selected: "first",
    routers: [],
    limits: new Map([
      [
        "home:fake",
        create(ProviderLimitsSchema, {
          provider: "home:fake",
          windows: [{ id: "weekly", usedFraction: 0.6 }],
        }),
      ],
    ]),
    usage: [
      create(SessionUsageSchema, {
        agent: "fake",
        native: "first",
        context: 110800n,
        window: 258400n,
        models: [{ cost: 1.25 }],
      }),
    ],
    nodeId: "synthetic-node",
    nodeName: "Development",
    nodeOS: "macos",
    route: { kind: "direct" },
    rtt: 12,
    topology: [
      { id: "synthetic-node", name: "Development", os: "macos", connection: "connected" },
      { id: "synthetic-offline", name: "Build", os: "linux", connection: "disconnected" },
    ],
    projects: [create(ProjectSchema, { path: "/synthetic/project" })],
    agents: [
      create(AgentSchema, {
        id: "fake",
        name: "Synthetic agent",
        ownOff: false,
        models: [
          {
            id: "sample-model",
            name: "Sample Model",
            efforts: [
              { id: "medium", name: "Medium" },
              { id: "high", name: "High" },
            ],
          },
        ],
        permissions: [{ id: "safe", label: "Ask before changes" }],
        providerDialects: ["openai.responses"],
      }),
    ],
  });
  client.snapshot.sessions = [
    create(SessionSchema, {
      id: "first",
      native: "first",
      model: "sample-model",
      permission: "safe",
      effort: "medium",
      title: "Review the navigation",
      agent: "fake",
      state: SessionState.IDLE,
      createdMs: BigInt(Date.now()),
      cwd: "/synthetic/project",
      branch: "feature/navigation",
      background: [
        {
          call: "synthetic-call",
          title: "Survey the settings pages",
          kind: ToolKind.DELEGATE,
          sinceMs: BigInt(Date.now() - 90000),
        },
      ],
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
