import { create } from "@bufbuild/protobuf";
import {
  AdmissionSettingsSchema,
  AgentInstallationsSchema,
  AgentSchema,
  AgentState,
  ConfiguredPluginSchema,
  PasswordSchema,
  PluginConfigFieldSchema,
  PluginConfigSchema,
  PluginConfigSummarySchema,
  PluginDetailSchema,
  PluginGrantSchema,
  PluginInstanceSchema,
  PluginStatsSchema,
  type RouterSettings,
  SessionSchema,
  SessionState,
} from "@vandra/app";
import { Button } from "agentui/native";
import { mount, Storage, setColorScheme, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import type { PluginDetailEntry, PluginListEntry, PluginOpRecord } from "./src/client/plugins.ts";
import { languagePreference } from "./src/language.ts";
import { PluginDetailPage } from "./src/views/PluginDetailPage.tsx";
import { PluginsList } from "./src/views/PluginsList.tsx";
import type { ReferenceCatalog } from "./src/views/pluginSchema.ts";

const enc = (value: unknown) => new TextEncoder().encode(JSON.stringify(value));

const compactSchema = (chinese: boolean, node: boolean) =>
  enc({
    type: "object",
    "x-ui": {
      version: 1,
      groups: [
        { id: "idle", title: chinese ? "自动压缩" : "Automatic compaction" },
        { id: "queue", title: chinese ? "队列" : "Queue", advanced: true },
      ],
    },
    properties: {
      compactThreshold: {
        type: "integer",
        title: chinese ? "压缩阈值" : "Compact at",
        description: chinese
          ? "设为 0 可关闭自动压缩。"
          : "Set to zero to turn off automatic compaction.",
        minimum: 0,
        maximum: 1000000,
        default: 300000,
        "x-ui": { group: "idle", unit: "tokens", scopes: ["node", "session"] },
      },
      ...(node
        ? {
            compactRules: {
              type: "string",
              title: chinese ? "Agent 和模型规则" : "Agent and model rules",
              maxLength: 4096,
              "x-ui": {
                group: "idle",
                scopes: ["node"],
                control: "table",
                table: {
                  maxRows: 64,
                  columns: [
                    {
                      title: {
                        en: "Agent ID",
                        "zh-Hans": "Agent ID",
                        ja: "エージェント ID",
                        ko: "에이전트 ID",
                      },
                      initial: "*",
                    },
                    {
                      title: {
                        en: "Model ID",
                        "zh-Hans": "模型 ID",
                        ja: "モデル ID",
                        ko: "모델 ID",
                      },
                      initial: "*",
                      separator: "/",
                    },
                    {
                      title: {
                        en: "Tokens or context %",
                        "zh-Hans": "Token 数或上下文占比",
                        ja: "トークン数または使用率 (%)",
                        ko: "토큰 수 또는 컨텍스트 비율 (%)",
                      },
                      initial: "60%",
                      separator: "=",
                    },
                  ],
                },
              },
            },
          }
        : {}),
      compactPriority: {
        type: "boolean",
        title: chinese ? "优先处理压缩任务" : "Give compaction urgent priority",
        default: true,
        "x-ui": { group: "queue", scopes: ["node", "session"] },
      },
    },
  });

const SAMPLE_SCHEMA = enc({
  type: "object",
  "x-ui": {
    version: 1,
    groups: [
      { id: "general", title: "General" },
      { id: "remote", title: "Remote model", advanced: true },
    ],
  },
  required: ["mode"],
  properties: {
    mode: {
      type: "string",
      title: "Mode",
      enum: ["brief", "full"],
      maxLength: 16,
      default: "brief",
      "x-ui": { group: "general", scopes: ["node", "session"] },
    },
    note: {
      type: "string",
      title: "Summary label",
      description: "Shown only in full mode.",
      maxLength: 64,
      "x-ui": {
        group: "general",
        scopes: ["node", "session"],
        visibleWhen: { field: "mode", equals: "full" },
      },
    },
    provider: {
      type: "string",
      title: "Provider",
      maxLength: 64,
      "x-ui": { group: "remote", scopes: ["node", "session"], control: "provider" },
    },
    model: {
      type: "string",
      title: "Model",
      maxLength: 64,
      "x-ui": {
        group: "remote",
        scopes: ["node", "session"],
        control: "model",
        provider: "provider",
      },
    },
    apiKey: {
      type: "string",
      title: "API key",
      maxLength: 128,
      secret: true,
      "x-ui": { group: "remote", scopes: ["node"] },
    },
  },
});

const demoPlugins = [
  create(PluginInstanceSchema, {
    id: "claude",
    name: "Claude Code",
    version: "2.1.8",
    kind: "agent",
    generation: "g1",
    enabled: true,
    hosted: false,
  }),
  create(PluginInstanceSchema, {
    id: "codex",
    name: "Codex",
    version: "0.114",
    kind: "agent",
    generation: "g1",
    enabled: true,
    hosted: false,
  }),
  create(PluginInstanceSchema, {
    id: "auto-compact",
    name: "Auto-compact",
    version: "0.2.0",
    kind: "compact_policy",
    category: "automation",
    icon: "RotateClockwise",
    description: { en: "Set thresholds by agent and model." },
    generation: "g2",
    enabled: true,
    hosted: true,
    config: create(PluginConfigSummarySchema, {
      version: 1,
      fields: 3,
      editable: true,
      schemaRevision: "s1",
    }),
  }),
  create(PluginInstanceSchema, {
    id: "sticky",
    name: "Sticky routing",
    version: "0.2.0",
    kind: "router",
    settingsPage: "providers",
    category: "routing",
    icon: "CloudServer",
    description: { en: "Keep using the last reachable model provider." },
    generation: "g1",
    enabled: true,
    hosted: true,
  }),
  create(PluginInstanceSchema, {
    id: "dangerous",
    name: "Automatic approval",
    version: "0.1.0",
    kind: "approvals",
    generation: "g1",
    enabled: true,
    hosted: false,
    asks: ["approvals.decide"],
  }),
  create(PluginInstanceSchema, {
    id: "password",
    name: "Password",
    version: "0.1.0",
    kind: "admission",
    generation: "g1",
    enabled: true,
    hosted: false,
    asks: ["admission.vouch"],
  }),
  create(PluginInstanceSchema, {
    id: "oidc",
    name: "OpenID Connect",
    version: "0.1.0",
    kind: "admission",
    generation: "g1",
    enabled: true,
    hosted: false,
    asks: ["admission.vouch", "admission.http"],
  }),
  create(PluginInstanceSchema, {
    id: "sample",
    name: "Summary helper",
    version: "0.1.0",
    kind: "other",
    generation: "g1",
    enabled: true,
    hosted: true,
    config: create(PluginConfigSummarySchema, {
      version: 1,
      fields: 5,
      editable: true,
      schemaRevision: "s-sample",
    }),
  }),
];

const demoAgents = [
  create(AgentSchema, {
    id: "claude",
    name: "Claude Code",
    version: "2.1.8",
    state: AgentState.READY,
    account: { label: "Pro", email: "user@example.invalid" },
  }),
  create(AgentSchema, {
    id: "codex",
    name: "Codex",
    version: "0.114",
    state: AgentState.SIGNED_OUT,
  }),
  create(AgentSchema, {
    id: "local-helper",
    name: "Custom helper",
    version: "1.0.0",
    state: AgentState.READY,
  }),
];

const demoInstallations = new Map([
  [
    "claude",
    create(AgentInstallationsSchema, {
      candidates: [{ id: "inst-1", path: "/usr/local/bin/claude", version: "2.1.8" }],
    }),
  ],
]);

const demoSessions = [
  create(SessionSchema, {
    id: "sess-alpha",
    title: "Release notes",
    agent: "claude",
    state: SessionState.IDLE,
  }),
  create(SessionSchema, {
    id: "sess-beta",
    title: "Design review",
    agent: "claude",
    state: SessionState.IDLE,
  }),
];

const demoCatalog: ReferenceCatalog = {
  providers: [
    { id: "acme-east", models: ["model-fast", "model-deep"] },
    { id: "acme-west", models: ["model-lite"] },
  ],
};

const demoRouterSettings: RouterSettings = {
  $typeName: "vandra.app.v1.RouterSettings",
  router: "sticky",
  changedMs: 0n,
  nodes: {},
  explicitDefault: true,
};

function makeCompactDetail(opts: {
  chinese?: boolean;
  scope: "node" | "session";
  sessionId?: string;
  threshold: number;
  localThreshold?: number;
  restoreThreshold: number;
  priority: boolean;
  localPriority?: boolean;
  editable: boolean;
  reason?: string;
  revision: string;
}): PluginDetailEntry {
  return {
    status: "ready",
    refreshing: false,
    updatedAt: Date.now(),
    detail: create(PluginDetailSchema, {
      plugin: opts.chinese
        ? create(PluginInstanceSchema, { ...demoPlugins[2], name: "自动压缩" })
        : demoPlugins[2],
      fresh: true,
      grants: [
        create(PluginGrantSchema, {
          permission: "compact.policy",
          tier: "standard",
          scopeKind: "network",
        }),
      ],
      config: create(PluginConfigSchema, {
        scope: opts.scope,
        sessionId: opts.sessionId ?? "",
        revision: opts.revision,
        parentRevision: opts.scope === "session" ? "r-node-1" : "",
        schemaRevision: "s1",
        schemaJson: compactSchema(Boolean(opts.chinese), opts.scope === "node"),
        fields: [
          ...(opts.scope === "node"
            ? [
                create(PluginConfigFieldSchema, {
                  name: "compactRules",
                  editable: opts.editable,
                  visible: true,
                }),
              ]
            : []),
          create(PluginConfigFieldSchema, {
            name: "compactThreshold",
            localJson:
              opts.localThreshold !== undefined ? enc(opts.localThreshold) : new Uint8Array(),
            effectiveJson: enc(opts.threshold),
            restoreJson: enc(opts.restoreThreshold),
            source:
              opts.localThreshold !== undefined
                ? opts.scope
                : opts.scope === "session"
                  ? "node"
                  : "default",
            editable: opts.editable,
            reason: opts.reason ?? "",
            visible: true,
          }),
          create(PluginConfigFieldSchema, {
            name: "compactPriority",
            localJson:
              opts.localPriority !== undefined ? enc(opts.localPriority) : new Uint8Array(),
            effectiveJson: enc(opts.priority),
            restoreJson: enc(true),
            source:
              opts.localPriority !== undefined
                ? opts.scope
                : opts.scope === "session"
                  ? "node"
                  : "default",
            editable: opts.editable,
            reason: opts.reason ?? "",
            visible: true,
          }),
        ],
      }),
    }),
    stats: create(PluginStatsSchema, {
      instance: "auto-compact",
      calls: 42n,
      failures: 0n,
      timeouts: 0n,
    }),
  };
}

function makeSampleDetail(): PluginDetailEntry {
  return {
    status: "ready",
    refreshing: false,
    updatedAt: Date.now(),
    detail: create(PluginDetailSchema, {
      plugin: demoPlugins[7],
      fresh: true,
      config: create(PluginConfigSchema, {
        scope: "node",
        revision: "r-sample-1",
        schemaRevision: "s-sample",
        schemaJson: SAMPLE_SCHEMA,
        fields: [
          create(PluginConfigFieldSchema, {
            name: "mode",
            localJson: enc("brief"),
            effectiveJson: enc("brief"),
            restoreJson: enc("brief"),
            source: "node",
            editable: true,
            visible: true,
          }),
          create(PluginConfigFieldSchema, {
            name: "note",
            effectiveJson: new Uint8Array(),
            restoreJson: new Uint8Array(),
            editable: true,
            visible: false,
          }),
          create(PluginConfigFieldSchema, {
            name: "provider",
            localJson: enc("acme-east"),
            effectiveJson: enc("acme-east"),
            restoreJson: new Uint8Array(),
            source: "node",
            editable: true,
            visible: true,
          }),
          create(PluginConfigFieldSchema, {
            name: "model",
            localJson: enc("model-fast"),
            effectiveJson: enc("model-fast"),
            restoreJson: new Uint8Array(),
            source: "node",
            editable: true,
            visible: true,
          }),
          create(PluginConfigFieldSchema, {
            name: "apiKey",
            editable: false,
            reason: "this setting cannot be changed here yet",
            secretSet: true,
            visible: true,
          }),
        ],
      }),
    }),
  };
}

type DemoScene =
  | "router"
  | "list"
  | "detail"
  | "detail-zh"
  | "sample"
  | "saving"
  | "conflict"
  | "failure"
  | "no-permission"
  | "legacy-node";

mount(() => {
  setColorScheme("dark");
  languagePreference.set("en");
  const scene = signal<DemoScene>("list");
  const conflictShown = signal(false);
  const refreshed = signal(false);
  const scheme = signal<"dark" | "light">("dark");
  const selectedSession = signal<string | undefined>(undefined);

  const readyList: PluginListEntry = {
    status: "ready",
    plugins: demoPlugins,
    updatedAt: Date.now(),
    refreshing: false,
  };
  const legacyList: PluginListEntry = {
    status: "needs-update",
    plugins: [],
    refreshing: false,
  };

  const router = demoPlugins.find((p) => p.kind === "router")!;
  const routerDetail: PluginDetailEntry = {
    status: "ready",
    refreshing: false,
    updatedAt: Date.now(),
    detail: create(PluginDetailSchema, { plugin: router, fresh: true }),
  };
  const baseCompact = makeCompactDetail({
    scope: "node",
    threshold: 240000,
    localThreshold: 240000,
    restoreThreshold: 300000,
    priority: true,
    editable: true,
    revision: "r-node-1",
  });
  const chineseCompact = makeCompactDetail({
    chinese: true,
    scope: "node",
    threshold: 1000000,
    localThreshold: 1000000,
    restoreThreshold: 300000,
    priority: true,
    localPriority: true,
    editable: true,
    revision: "r-node-zh",
  });
  const sessionCompact = makeCompactDetail({
    scope: "session",
    sessionId: "sess-alpha",
    threshold: 180000,
    localThreshold: 180000,
    restoreThreshold: 240000,
    priority: true,
    editable: true,
    revision: "r-sess-1",
  });
  const secondSession = makeCompactDetail({
    scope: "session",
    sessionId: "sess-beta",
    threshold: 150000,
    localThreshold: 150000,
    restoreThreshold: 240000,
    priority: true,
    editable: true,
    revision: "r-sess-2",
  });
  const readOnlyCompact = makeCompactDetail({
    scope: "node",
    threshold: 240000,
    localThreshold: 240000,
    restoreThreshold: 300000,
    priority: true,
    editable: false,
    reason: "Managing this Node is required.",
    revision: "r-node-ro",
  });
  const serverChangedCompact = makeCompactDetail({
    scope: "node",
    threshold: 190000,
    localThreshold: 190000,
    restoreThreshold: 300000,
    priority: false,
    localPriority: false,
    editable: true,
    revision: "r-node-2",
  });

  readOnlyCompact.detail!.grants = [
    create(PluginGrantSchema, { permission: "compact.policy", expiresMs: 1n }),
    create(PluginGrantSchema, { permission: "compact.policy", revoked: true }),
  ];

  const savingOp: PluginOpRecord = {
    key: "demo:saving",
    networkId: "net-demo",
    nodeId: "node-a",
    instance: "auto-compact",
    scope: "node",
    sessionId: "",
    action: "configure",
    phase: "pending",
    updatedAt: Date.now(),
  };

  const saving = signal<PluginOpRecord | undefined>(savingOp);

  const conflictOp: PluginOpRecord = {
    key: "demo:conflict",
    networkId: "net-demo",
    nodeId: "node-a",
    instance: "auto-compact",
    scope: "node",
    sessionId: "",
    action: "configure",
    phase: "conflict",
    conflict: create(ConfiguredPluginSchema, {
      conflict: true,
      revision: "r-node-2",
      current: serverChangedCompact.detail!.config,
    }),
    updatedAt: Date.now(),
  };

  const failureOp: PluginOpRecord = {
    key: "demo:failure",
    networkId: "net-demo",
    nodeId: "node-a",
    instance: "auto-compact",
    scope: "node",
    sessionId: "",
    action: "configure",
    phase: "rejected",
    error: "invalid setting: compactThreshold must be 0 to 1000000 tokens",
    updatedAt: Date.now(),
  };

  void Storage.setItem("plugins-demo-ready", "true");

  const scenes: readonly DemoScene[] = [
    "list",
    "detail",
    "detail-zh",
    "sample",
    "saving",
    "conflict",
    "failure",
    "no-permission",
    "legacy-node",
  ];

  return (
    <Window id="plugins-demo" title="Plugins demo">
      <View testID="plugins-demo" class="flex-1 min-h-0 bg-background text-foreground">
        <View class="flex-row flex-wrap items-center gap-1 border-b border-border px-3 py-2">
          <Each of={scenes} key={(item) => item}>
            {(item) => (
              <Button
                testID={`demo-scene:${item()}`}
                size="sm"
                variant={scene() === item() ? "default" : "ghost"}
                onPress={() => {
                  languagePreference.set(item() === "detail-zh" ? "zh-Hans" : "en");
                  conflictShown.set(false);
                  saving.set(savingOp);
                  refreshed.set(false);
                  scene.set(item());
                  selectedSession.set(undefined);
                  void Storage.setItem("plugins-demo-scene", item());
                }}
              >
                {item()}
              </Button>
            )}
          </Each>
          <Button
            testID="demo-theme-toggle"
            size="sm"
            variant="outline"
            onPress={() => {
              const next = scheme() === "dark" ? "light" : "dark";
              scheme.set(next);
              setColorScheme(next);
            }}
          >
            {scheme()}
          </Button>
        </View>
        <View class="flex-1 min-h-0">
          <If when={scene() === "list"}>
            <PluginsList
              networkName="Example Network"
              machineName="Workstation"
              machineId="node-a"
              machines={[
                { id: "node-a", name: "Workstation" },
                { id: "node-b", name: "Build box", offline: true },
              ]}
              list={readyList}
              agents={demoAgents}
              password={create(PasswordSchema, { enabled: true })}
              admissionMethods={[
                create(AdmissionSettingsSchema, {
                  id: "oidc",
                  name: "OpenID Connect",
                  enabled: true,
                  active: true,
                }),
              ]}
              routerSettings={demoRouterSettings}
              onSelectPlugin={(id) => {
                void Storage.setItem("plugins-demo-selected", id);
                if (id === router.id) scene.set("router");
                else scene.set(id === "sample" ? "sample" : "detail");
              }}
              onRefresh={() => void Storage.setItem("plugins-demo-refreshed", "true")}
            />
          </If>

          <If when={scene() === "router"}>
            <PluginDetailPage
              instanceId={router.id}
              summary={router}
              nodeDetail={routerDetail}
              machineName="Workstation"
              networkName="Example Network"
              agents={demoAgents}
              onBack={() => scene.set("list")}
              onOpenProviders={() => void Storage.setItem("plugins-demo-page", "providers")}
            />
          </If>
          <If when={scene() === "detail"}>
            <PluginDetailPage
              instanceId="auto-compact"
              summary={demoPlugins[2]}
              nodeDetail={refreshed() ? serverChangedCompact : baseCompact}
              onRefresh={() => refreshed.set(true)}
              sessionDetail={selectedSession() === "sess-beta" ? secondSession : sessionCompact}
              selectedSessionId={selectedSession()}
              machineName="Workstation"
              networkName="Example Network"
              agents={demoAgents}
              installations={demoInstallations}
              sessions={demoSessions}
              catalog={demoCatalog}
              onBack={() => scene.set("list")}
              onSelectSession={(sid) => {
                selectedSession.set(sid);
                void Storage.setItem("plugins-demo-session", sid ?? "node");
              }}
              onSaveConfig={async (target, input) => {
                void Storage.setItem("plugins-demo-saved", JSON.stringify({ target, input }));
              }}
            />
          </If>

          <If when={scene() === "detail-zh"}>
            <PluginDetailPage
              instanceId="auto-compact"
              summary={demoPlugins[2]}
              nodeDetail={chineseCompact}
              machineName="工作站"
              networkName="示例网络"
              agents={demoAgents}
              sessions={[]}
              onSelectSession={(sid) => selectedSession.set(sid)}
              onSaveConfig={async (target, input) => {
                void Storage.setItem("plugins-demo-saved", JSON.stringify({ target, input }));
              }}
              onBack={() => {
                languagePreference.set("en");
                scene.set("list");
              }}
            />
          </If>

          <If when={scene() === "sample"}>
            <PluginDetailPage
              instanceId="sample"
              summary={demoPlugins[7]}
              nodeDetail={makeSampleDetail()}
              machineName="Workstation"
              networkName="Example Network"
              agents={demoAgents}
              sessions={demoSessions}
              catalog={demoCatalog}
              onBack={() => scene.set("list")}
              onSaveConfig={async (target, input) => {
                void Storage.setItem(
                  "plugins-demo-sample-saved",
                  JSON.stringify({ target, input }),
                );
              }}
            />
          </If>

          <If when={scene() === "saving"}>
            <PluginDetailPage
              instanceId="auto-compact"
              summary={demoPlugins[2]}
              nodeDetail={baseCompact}
              machineName="Workstation"
              networkName="Example Network"
              agents={demoAgents}
              sessions={demoSessions}
              configOp={saving()}
              onBack={() => scene.set("list")}
              onStopWaiting={() => {
                saving.set({ ...savingOp, phase: "uncertain" });
                void Storage.setItem("plugins-demo-stopped", "true");
              }}
              onCheckOutcome={() => {
                saving.set({
                  ...savingOp,
                  phase: "uncertain",
                  checkStatus: "missing",
                  reviewedState: true,
                });
              }}
              onReviewed={(key) => {
                if (key === savingOp.key) saving.set(undefined);
              }}
            />
          </If>

          <If when={scene() === "conflict"}>
            <PluginDetailPage
              instanceId="auto-compact"
              summary={demoPlugins[2]}
              nodeDetail={conflictShown() ? serverChangedCompact : baseCompact}
              machineName="Workstation"
              networkName="Example Network"
              agents={demoAgents}
              sessions={demoSessions}
              configOp={conflictShown() ? conflictOp : undefined}
              onSaveConfig={async () => {
                conflictShown.set(true);
              }}
              onDismissOp={() => conflictShown.set(false)}
              onBack={() => scene.set("list")}
              onRefresh={() => void Storage.setItem("plugins-demo-reloaded", "true")}
            />
          </If>

          <If when={scene() === "failure"}>
            <PluginDetailPage
              instanceId="auto-compact"
              summary={demoPlugins[2]}
              nodeDetail={baseCompact}
              machineName="Workstation"
              networkName="Example Network"
              agents={demoAgents}
              sessions={demoSessions}
              configOp={failureOp}
              onBack={() => scene.set("list")}
            />
          </If>

          <If when={scene() === "no-permission"}>
            <PluginDetailPage
              instanceId="auto-compact"
              summary={demoPlugins[2]}
              nodeDetail={readOnlyCompact}
              machineName="Workstation"
              networkName="Example Network"
              agents={demoAgents}
              sessions={demoSessions}
              onBack={() => scene.set("list")}
            />
          </If>

          <If when={scene() === "legacy-node"}>
            <PluginsList
              networkName="Example Network"
              machineName="Build box"
              machineId="node-b"
              list={legacyList}
              agents={[]}
              onSelectPlugin={() => {}}
              onOpenUpdates={() => void Storage.setItem("plugins-demo-updates", "true")}
            />
          </If>
        </View>
      </View>
    </Window>
  );
});
