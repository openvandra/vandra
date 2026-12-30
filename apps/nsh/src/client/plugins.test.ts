import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { Failure, Uncertain } from "@openvandra/keywire/state";
import {
  ConfiguredPluginSchema,
  ConfigurePluginSchema,
  ListedPluginsSchema,
  PluginConfigFieldSchema,
  PluginConfigSchema,
  PluginDetailSchema,
  PluginInstanceSchema,
  PluginOutcomeSchema,
  ReadPluginOpSchema,
  SessionSchema,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { barArea } from "../vertical-bar.ts";
import { NativeClient } from "./client.ts";
import { PageHistory } from "./page-history.ts";
import { sameVersion } from "./plugin-drafts.ts";
import { pluginMachines, pluginSessions } from "./plugin-target.ts";
import {
  detailCacheKey,
  PluginMemory,
  type PluginRemote,
  PluginsClient,
  pluginConfigureWritesStatus,
  pluginOpKey,
} from "./plugins.ts";

const enc = (value: unknown) => new TextEncoder().encode(JSON.stringify(value));

const COMPACT_SCHEMA = enc({
  type: "object",
  "x-ui": { version: 1 },
  properties: {
    compactThreshold: {
      type: "integer",
      title: "Compact at",
      minimum: 0,
      maximum: 1000000,
      default: 300000,
      "x-ui": { unit: "tokens", scopes: ["node", "session"] },
    },
  },
});

function makeDetail(revision: string, threshold: number, editable = true, reason = "") {
  return create(PluginDetailSchema, {
    plugin: create(PluginInstanceSchema, {
      id: "idle-compact",
      name: "Idle compaction",
      kind: "compact_policy",
      generation: "g1",
      enabled: true,
      hosted: true,
    }),
    config: create(PluginConfigSchema, {
      scope: "node",
      revision,
      schemaRevision: "s1",
      schemaJson: COMPACT_SCHEMA,
      fields: [
        create(PluginConfigFieldSchema, {
          name: "compactThreshold",
          localJson: enc(threshold),
          effectiveJson: enc(threshold),
          restoreJson: enc(300000),
          source: "node",
          editable,
          reason,
          visible: true,
        }),
      ],
    }),
  });
}

function fakeRemote(handlers: Partial<PluginRemote>): PluginRemote {
  return {
    pendingCommands: () => [],
    query: async () => new Uint8Array(),
    command: async () => ({ accepted: true as const }),
    outcome: async () => ({ state: "unknown" as const, epoch: new Uint8Array() }),
    ...handlers,
  };
}

test("cached plugins remain visible during refresh and late reads are dropped", async () => {
  const client = new PluginsClient();
  const cached = [
    create(PluginInstanceSchema, { id: "idle-compact", name: "Cached", kind: "compact_policy" }),
  ];
  client.seedList("net-1", "node-1", cached);
  expect(client.getList("net-1", "node-1").plugins[0]?.name).toBe("Cached");

  let resolveFirst!: (bytes: Uint8Array) => void;
  let calls = 0;
  const remote = fakeRemote({
    query: () => {
      calls++;
      if (calls === 1) {
        return new Promise<Uint8Array>((resolve) => {
          resolveFirst = resolve;
        });
      }
      return Promise.resolve(
        toBinary(
          ListedPluginsSchema,
          create(ListedPluginsSchema, {
            plugins: [
              create(PluginInstanceSchema, {
                id: "idle-compact",
                name: "Fresh",
                kind: "compact_policy",
              }),
            ],
          }),
        ),
      );
    },
  });

  const first = client.refreshList("net-1", "node-1", remote);
  // Cached entry stays visible while refreshing in background.
  expect(client.getList("net-1", "node-1").refreshing).toBe(true);
  expect(client.getList("net-1", "node-1").plugins[0]?.name).toBe("Cached");

  // Second refresh completes before the first; late first response must be ignored.
  await client.refreshList("net-1", "node-1", remote);
  expect(client.getList("net-1", "node-1").plugins[0]?.name).toBe("Fresh");

  resolveFirst(
    toBinary(
      ListedPluginsSchema,
      create(ListedPluginsSchema, {
        plugins: [
          create(PluginInstanceSchema, {
            id: "idle-compact",
            name: "Stale",
            kind: "compact_policy",
          }),
        ],
      }),
    ),
  );
  await first;
  expect(client.getList("net-1", "node-1").plugins[0]?.name).toBe("Fresh");
});

test("a disconnected machine ignores a response from its previous connection", async () => {
  const client = new PluginsClient();
  const remote = fakeRemote({});
  const pending = client.refreshList("net", "node", remote);
  await client.refreshList("net", "node", undefined);
  await pending;
  expect(client.getList("net", "node").status).toBe("offline");
  await client.refreshList("net", "node", remote);
  expect(client.getList("net", "node").status).toBe("ready");
});

test("a list of 30 plugins loads in one request", async () => {
  const client = new PluginsClient();
  const thirty = Array.from({ length: 30 }, (_, i) =>
    create(PluginInstanceSchema, {
      id: `sample-${i}`,
      name: `Plugin ${i}`,
      kind: "other",
      enabled: true,
    }),
  );
  const remote = fakeRemote({
    query: () =>
      Promise.resolve(
        toBinary(ListedPluginsSchema, create(ListedPluginsSchema, { plugins: thirty })),
      ),
  });
  const entry = await client.refreshList("net-1", "node-1", remote);
  expect(entry.status).toBe("ready");
  expect(entry.plugins.length).toBe(30);
});

test("timeout keeps the original command ID for plugin.op and blocks resubmission", async () => {
  const client = new PluginsClient();
  const wireId = new Uint8Array(16).fill(0xab);
  const pending: ReturnType<PluginRemote["pendingCommands"]> = [];
  const commandsSent: string[] = [];
  const opQueries: Uint8Array[] = [];
  let opStatus: "pending" | "accepted" = "pending";

  const remote = fakeRemote({
    pendingCommands: () => pending,
    command: (name, payload = new Uint8Array()) => {
      commandsSent.push(name);
      pending.push({ id: wireId, name, payload, sinceMs: Date.now() });
      // Never resolves — forces timeout.
      return new Promise<never>(() => {});
    },
    query: (name, args) => {
      if (name === "plugin.op") {
        const req = fromBinary(ReadPluginOpSchema, args);
        opQueries.push(req.commandId);
        return Promise.resolve(
          toBinary(
            PluginOutcomeSchema,
            create(PluginOutcomeSchema, {
              method: "plugin.configure",
              status: opStatus,
              result:
                opStatus === "accepted"
                  ? toBinary(
                      ConfiguredPluginSchema,
                      create(ConfiguredPluginSchema, { revision: "r2", instance: "idle-compact" }),
                    )
                  : new Uint8Array(),
            }),
          ),
        );
      }
      if (name === "plugin.info") {
        return Promise.resolve(toBinary(PluginDetailSchema, makeDetail("r2", 180000)));
      }
      return Promise.resolve(new Uint8Array());
    },
  });

  client.seedDetail("net-1", "node-1", "idle-compact", makeDetail("r1", 240000));

  let caught: unknown;
  try {
    await client.configure(
      "net-1",
      "node-1",
      remote,
      {
        instance: "idle-compact",
        generation: "g1",
        target: { scope: "node" },
        schemaRevision: "s1",
        expectedRevision: "r1",
        set: { compactThreshold: 180000 },
        unset: [],
      },
      { timeoutMs: 20 },
    );
  } catch (cause) {
    caught = cause;
  }
  expect(caught instanceof Uncertain).toBe(true);

  const key = pluginOpKey("net-1", "node-1", "idle-compact", "configure", { scope: "node" });
  await new Promise((resolve) => setTimeout(resolve, 0));
  const op = client.getOp("net-1", "node-1", "idle-compact", "configure", { scope: "node" });
  expect(op?.phase).toBe("uncertain");
  expect(op?.commandId).toEqual(wireId);
  // Cached detail did NOT optimistically change before confirmation.
  expect(client.getDetail("net-1", "node-1", "idle-compact").detail?.config?.revision).toBe("r1");

  // Re-submitting while uncertain is blocked — never auto-resends.
  await expect(
    client.configure("net-1", "node-1", remote, {
      instance: "idle-compact",
      generation: "g1",
      target: { scope: "node" },
      schemaRevision: "s1",
      expectedRevision: "r1",
      set: { compactThreshold: 180000 },
      unset: [],
    }),
  ).rejects.toThrow("Previous operation has not finished");
  expect(commandsSent).toEqual(["plugin.configure"]);

  // The single automatic check still reports pending.
  expect(client.getOp("net-1", "node-1", "idle-compact", "configure")?.phase).toBe("uncertain");
  expect(client.getOp("net-1", "node-1", "idle-compact", "configure")?.checkStatus).toBe("pending");
  expect(opQueries.length).toBe(1);
  expect(opQueries[0]).toEqual(wireId);
  expect(commandsSent).toEqual(["plugin.configure"]);

  // Once Node reports accepted, checkOutcome settles and refreshes plugin.info.
  opStatus = "accepted";
  await client.checkOutcome(key, remote);
  expect(client.getOp("net-1", "node-1", "idle-compact", "configure")?.phase).toBe("accepted");
  expect(opQueries.length).toBe(2);
  expect(opQueries[1]).toEqual(wireId);
  expect(commandsSent).toEqual(["plugin.configure"]);
});

test("locking one plugin switch leaves other plugins available", async () => {
  const client = new PluginsClient();
  let releaseEnable!: () => void;
  const remote = fakeRemote({
    query: async (name) => {
      if (name !== "plugin.info") return new Uint8Array();
      const detail = makeDetail("r1", 240000);
      if (client.getOp("net-1", "node-1", "sticky", "enable")?.phase === "verifying") {
        detail.plugin!.id = "sticky";
      }
      return toBinary(PluginDetailSchema, detail);
    },
    command: (name) => {
      if (name === "plugin.enable") {
        return new Promise<{ accepted: true }>((resolve) => {
          releaseEnable = () => resolve({ accepted: true });
        });
      }
      return Promise.resolve({ accepted: true as const });
    },
  });

  const first = client.enable("net-1", "node-1", remote, "sticky", { timeoutMs: 5000 });
  expect(client.getOp("net-1", "node-1", "sticky", "enable")?.phase).toBe("pending");
  expect(client.getOp("net-1", "node-1", "idle-compact", "restart")).toBeUndefined();

  // Unrelated plugin operation proceeds immediately without waiting on sticky.
  await client.restart("net-1", "node-1", remote, "idle-compact");
  await tick();
  expect(client.getOp("net-1", "node-1", "idle-compact", "restart")?.phase).toBe("accepted");

  releaseEnable();
  await first;
  await tick();
  expect(client.getOp("net-1", "node-1", "sticky", "enable")?.phase).toBe("accepted");
});

test("a refusal clears only the affected machine in its Network", async () => {
  const client = new PluginsClient();
  client.seedDetail("net-1", "node-a", "idle-compact", makeDetail("r1", 240000));
  client.seedList("net-1", "node-b", [
    create(PluginInstanceSchema, { id: "sticky", name: "Sticky", kind: "router" }),
  ]);
  client.seedList("net-2", "node-a", [
    create(PluginInstanceSchema, { id: "oidc", name: "OIDC", kind: "admission" }),
  ]);

  // Forbidden on node-a clears node-a cache without touching node-b or net-2.
  const forbiddenRemote = fakeRemote({
    query: () => Promise.reject(new Failure("forbidden", "no access")),
  });
  const res = await client.refreshList("net-1", "node-a", forbiddenRemote);
  expect(res.status).toBe("forbidden");
  expect(client.getDetail("net-1", "node-a", "idle-compact").detail).toBeUndefined();
  expect(client.getList("net-1", "node-b").plugins[0]?.id).toBe("sticky");
  expect(client.getList("net-2", "node-a").plugins[0]?.id).toBe("oidc");

  // Clearing net-1 leaves net-2 untouched.
  client.clearNetwork("net-1");
  expect(client.getList("net-1", "node-b").plugins.length).toBe(0);
  expect(client.getList("net-2", "node-a").plugins[0]?.id).toBe("oidc");

  // Plugins has its own navigation area and history state.
  expect(barArea("plugins", undefined)).toBe("plugins");
  const history = new PageHistory();
  history.push({ page: "plugins", networkId: "net-1", nodeId: "node-a", plugin: "idle-compact" });
  expect(history.back).toBe(true);
  expect(history.move(-1)?.page).toBe("conversations");
  expect(history.move(1)?.plugin).toBe("idle-compact");
});

test("a legacy Node signals that it needs an update", async () => {
  const client = new PluginsClient();
  const legacyRemote = fakeRemote({
    query: () => Promise.reject(new Failure("not_found", "no query named plugin.list")),
  });
  const entry = await client.refreshList("net-1", "node-old", legacyRemote);
  expect(entry.status).toBe("needs-update");
  expect(entry.plugins).toEqual([]);
  expect(pluginConfigureWritesStatus("refused")).toBe("needs-update");
  expect(pluginConfigureWritesStatus("allowed")).toBe("ready");
});

function tick() {
  return new Promise<void>((resolve) => setTimeout(resolve, 0));
}

const instance = "idle-compact";
const target = { scope: "node" } as const;
const saveRequest = {
  instance,
  generation: "g1",
  target,
  schemaRevision: "s1",
  expectedRevision: "r1",
  set: { compactThreshold: 180000 },
  unset: [],
};
const draft = (value: string) => ({ compactThreshold: { kind: "set", value } }) as const;
const info = (revision: string, value: number) =>
  toBinary(PluginDetailSchema, makeDetail(revision, value));

test("same-name machine options, cached forms and history use the peer key and session", () => {
  const client = new PluginsClient();
  const state = {
    nodeId: "key-a",
    nodeResourceId: "resource-a",
    nodeName: "Workstation",
    machines: ["resource-a", "resource-b"].map((node) => ({ node, name: "Workstation" })),
    sessionsReady: true,
    sessions: [create(SessionSchema, { id: "active" })],
    sidebarNodes: [
      {
        key: "key-b",
        resource: "resource-b",
        name: "Workstation",
        sessionsReady: true,
        sessions: [create(SessionSchema, { id: "other" })],
        projects: [],
        requests: [],
      },
    ],
  };
  const choices = pluginMachines(state);
  expect(choices.map((choice) => choice.id)).toEqual(["key-a", "key-b"]);
  expect(new Set(choices.map((choice) => choice.name)).size).toBe(2);
  expect(pluginSessions(state, "key-b")?.[0]?.id).toBe("other");
  state.sidebarNodes[0]!.sessionsReady = false;
  expect(pluginSessions(state, "key-b")).toBeUndefined();
  for (const option of choices)
    client.seedDetail("net", option.id, instance, makeDetail("r1", 240000));
  const a = detailCacheKey("net", "key-a", instance);
  const b = detailCacheKey("net", "key-b", instance);
  const config = client.getDetail("net", "key-a", instance).detail!.config!;
  client.drafts.update(a, config, "g1", draft("111111"));
  expect(client.getDetail("net", "key-b", instance).status).toBe("ready");
  expect(client.drafts.get(b)).toBeUndefined();
  expect(client.drafts.get(detailCacheKey("net", "key-a", "other"))).toBeUndefined();
  expect(client.drafts.get(detailCacheKey("other", "key-a", instance))).toBeUndefined();
  const history = new PageHistory();
  history.push({ page: "plugins", nodeId: choices[1]!.id, plugin: instance, session: "other" });
  history.push({ page: "plugins", nodeId: choices[0]!.id, plugin: instance });
  expect(history.move(-1)).toEqual({
    page: "plugins",
    nodeId: "key-b",
    plugin: instance,
    session: "other",
  });
  expect(client.drafts.get(a)?.fields).toEqual(draft("111111"));
});

test("refresh freezes both versions until the session draft conflict is resolved", async () => {
  const client = new PluginsClient();
  const scope = { scope: "session", sessionId: "one" } as const;
  const key = detailCacheKey("net", "peer", instance, scope);
  const original = makeDetail("r1", 240000);
  const config = original.config!;
  Object.assign(config, scope, { parentRevision: "p1" });
  client.seedDetail("net", "peer", instance, original, scope);
  client.drafts.update(key, config, "g1", draft("180000"));
  const edit = client.drafts.get(key)!;
  expect(sameVersion(edit, { ...config, parentRevision: "p2" }, "g1")).toBe(false);
  expect(sameVersion(edit, { ...config, revision: "r2" }, "g1")).toBe(false);
  expect(sameVersion(edit, config, "g2")).toBe(false);
  const changed = makeDetail("r2", 190000);
  Object.assign(changed.config!, scope, { parentRevision: "p2" });
  let sends = 0;
  const remote = fakeRemote({
    query: async () => toBinary(PluginDetailSchema, changed),
    command: async () => {
      sends++;
      return { accepted: true as const };
    },
  });
  await client.refreshDetail("net", "peer", instance, remote, scope);
  await expect(
    client.configure("net", "peer", remote, {
      ...saveRequest,
      target: scope,
      expectedRevision: "r2",
      parentRevision: "p2",
    }),
  ).rejects.toThrow("Review");
  expect(sends).toBe(0);
  expect(client.drafts.get(key)?.base.parentRevision).toBe("p1");
  expect(client.drafts.get(key)?.base.revision).toBe("r1");
});

test("a configuration receipt consumes only unchanged submitted entries once", async () => {
  const client = new PluginsClient();
  const key = detailCacheKey("net", "peer", instance);
  const original = makeDetail("r1", 240000);
  client.seedDetail("net", "peer", instance, original);
  client.drafts.update(key, original.config!, "g1", draft("180000"));
  let release!: (value: Uint8Array) => void;
  let sentRevision = "";
  const remote = fakeRemote({
    command: async (_, bytes) => {
      sentRevision = fromBinary(ConfigurePluginSchema, bytes!).expectedRevision;
      return {
        accepted: true as const,
        result: toBinary(
          ConfiguredPluginSchema,
          create(ConfiguredPluginSchema, { instance, revision: "r2", generation: "g1" }),
        ),
      };
    },
    query: () =>
      new Promise<Uint8Array>((resolve) => {
        release = resolve;
      }),
  });
  await client.configure("net", "peer", remote, { ...saveRequest, expectedRevision: "later" });
  expect(sentRevision).toBe("r1");
  expect(client.getOp("net", "peer", instance, "configure")?.phase).toBe("verifying");
  client.drafts.update(key, original.config!, "g1", draft("160000"));
  release(info("r2", 180000));
  await tick();
  expect(client.drafts.get(key)?.fields).toEqual(draft("160000"));
  expect(client.drafts.get(key)?.base.revision).toBe("r2");
  await client.refreshDetail(
    "net",
    "peer",
    instance,
    fakeRemote({ query: async () => info("r3", 170000) }),
  );
  expect(client.drafts.get(key)?.fields).toEqual(draft("160000"));
  expect(client.drafts.get(key)?.base.revision).toBe("r2");
});

test("a conflict receipt without current values reads the original target after navigation", async () => {
  const client = new PluginsClient();
  const key = detailCacheKey("net", "a", instance);
  client.drafts.update(key, makeDetail("r1", 240000).config!, "g1", draft("180000"));
  let release!: (bytes: Uint8Array) => void;
  const receipt = toBinary(
    ConfiguredPluginSchema,
    create(ConfiguredPluginSchema, { instance, conflict: true }),
  );
  const remote = fakeRemote({
    command: async () => {
      throw new Uncertain(new Uint8Array(16), "lost");
    },
    query: async (name) =>
      name === "plugin.op"
        ? toBinary(
            PluginOutcomeSchema,
            create(PluginOutcomeSchema, {
              status: "accepted",
              method: "plugin.configure",
              result: receipt,
            }),
          )
        : new Promise<Uint8Array>((resolve) => {
            release = resolve;
          }),
  });
  await client.configure("net", "a", remote, saveRequest).catch(() => {});
  await tick();
  client.seedDetail("net", "b", instance, makeDetail("other", 300000));
  release(info("r2", 190000));
  await tick();
  expect(client.getOp("net", "a", instance, "configure")?.conflict?.current?.revision).toBe("r2");
  expect(client.drafts.get(key)?.base.revision).toBe("r1");
  expect(client.getOp("net", "b", instance, "configure")).toBeUndefined();
  expect(client.getDetail("net", "b", instance).detail?.config?.revision).toBe("other");
});

test("runtime writes exclude each other through delayed and failed verification", async () => {
  const client = new PluginsClient();
  let fail!: (error: Error) => void;
  const sent: string[] = [];
  const remote = fakeRemote({
    command: async (name) => {
      sent.push(name);
      return { accepted: true as const };
    },
    query: async (name) =>
      name === "plugin.info"
        ? new Promise<Uint8Array>((_, reject) => {
            fail = reject;
          })
        : new Uint8Array(),
  });
  const phase = () => client.getOp("net", "peer", instance, "disable")?.phase;
  await client.disable("net", "peer", remote, instance);
  expect(phase()).toBe("verifying");
  await expect(client.restart("net", "peer", remote, instance)).rejects.toThrow(
    "Previous operation",
  );
  await expect(
    client.revoke("net", "peer", remote, { instance, permission: "read" }),
  ).rejects.toThrow("Previous operation");
  fail(new Error("disconnected"));
  await tick();
  expect(phase()).toBe("read-failed");
  await expect(client.enable("net", "peer", remote, instance)).rejects.toThrow(
    "Previous operation",
  );
  await client.refreshDetail(
    "net",
    "peer",
    instance,
    fakeRemote({ query: async () => info("r1", 200000) }),
  );
  expect(phase()).toBe("changed");
  expect(client.getDetail("net", "peer", instance).detail?.plugin?.enabled).toBe(true);
  expect(client.dismissOp("net", "peer", instance, "disable")).toBe(false);
  await expect(client.restart("net", "peer", remote, instance)).rejects.toThrow(
    "Previous operation",
  );
  client.acknowledgeReview(pluginOpKey("net", "peer", instance, "disable"));
  expect(phase()).toBeUndefined();
  expect(sent).toEqual(["plugin.disable"]);
  const stopped = makeDetail("r1", 200000);
  stopped.plugin!.disabledHere = true;
  const local = fakeRemote({ query: async () => toBinary(PluginDetailSchema, stopped) });
  await client.disable("net", "peer", local, instance);
  await tick();
  expect(phase()).toBe("accepted");
});

test("stop waiting, dismiss and press again checks the original wire command only", async () => {
  const client = new PluginsClient();
  const id = new Uint8Array(16).fill(21);
  const pending: ReturnType<PluginRemote["pendingCommands"]> = [];
  const checked: Uint8Array[] = [];
  let finish!: () => void;
  const remote = fakeRemote({
    pendingCommands: () => pending,
    command: (name, payload = new Uint8Array()) => {
      pending.push({ id, name, payload, sinceMs: Date.now() });
      return new Promise<never>(() => {});
    },
    query: (name, bytes) => {
      if (name !== "plugin.op") throw new Error("unexpected query");
      checked.push(fromBinary(ReadPluginOpSchema, bytes).commandId);
      return new Promise<Uint8Array>((resolve) => {
        finish = () =>
          resolve(
            toBinary(PluginOutcomeSchema, create(PluginOutcomeSchema, { status: "pending" })),
          );
      });
    },
  });
  const op = () => client.getOp("net", "peer", instance, "configure");
  const request = client.configure("net", "peer", remote, saveRequest).catch((cause) => cause);
  client.stopWaiting("net", "peer", instance, "configure");
  expect((await request) instanceof Uncertain).toBe(true);
  client.dismissOp("net", "peer", instance, "configure");
  expect(op()?.hidden).toBe(true);
  expect(op()?.commandId).toEqual(id);
  await expect(client.configure("net", "peer", remote, saveRequest)).rejects.toThrow(
    "Previous operation",
  );
  expect(op()?.phase).toBe("checking");
  expect(op()?.hidden).toBe(false);
  expect(checked).toEqual([id]);
  finish();
  await tick();
  expect(op()?.phase).toBe("uncertain");
  expect(pending.length).toBe(1);
});

test("unrecorded runtime actions require state verification or explicit review", async () => {
  const client = new PluginsClient();
  const id = new Uint8Array(16).fill(17);
  const ids: Uint8Array[] = [];
  const remote = fakeRemote({
    command: async () => {
      throw new Uncertain(id, "lost");
    },
    outcome: async (wire) => {
      ids.push(wire);
      return { state: "unknown" as const, epoch: new Uint8Array() };
    },
    query: async (name) => (name === "plugin.info" ? info("r2", 180000) : new Uint8Array()),
  });
  const op = () => client.getOp("net", "peer", instance, "enable");
  await client.enable("net", "peer", remote, instance).catch(() => {});
  await tick();
  expect(op()?.phase).toBe("accepted");
  await client.disable("net", "peer", remote, instance).catch(() => {});
  await tick();
  expect(ids).toEqual([id, id]);
  expect(op()?.phase).toBe("uncertain");
  expect(op()?.reviewedState).toBe(true);
  await expect(client.retry("net", "peer", remote, instance)).rejects.toThrow("Previous operation");
  client.acknowledgeReview(op()!.key);
  expect(op()).toBeUndefined();
});

test("late rejection stays on the original peer and sanitized text is bounded", async () => {
  const client = new PluginsClient();
  let reject!: (cause: Error) => void;
  const remote = fakeRemote({
    command: () =>
      new Promise<never>((_, fail) => {
        reject = fail;
      }),
  });
  const pending = client.disable("net", "a", remote, instance).catch(() => {});
  client.seedDetail("net", "b", instance, makeDetail("r1", 240000));
  reject(new Failure("forbidden", "bad\u202einput\u0000"));
  await pending;
  expect(client.getOp("net", "a", instance, "disable")?.error).toContain("bad input");
  expect(client.getOp("net", "b", instance, "disable")).toBeUndefined();
});

test("details are visible before stats and missing plugins do not imply an upgrade", async () => {
  const client = new PluginsClient();
  let release!: (bytes: Uint8Array) => void;
  const remote = fakeRemote({
    query: async (name) =>
      name === "plugin.stats"
        ? new Promise<Uint8Array>((resolve) => {
            release = resolve;
          })
        : info("r1", 240000),
  });
  const loading = client.refreshDetail("net", "peer", instance, remote, target, {
    includeStats: true,
  });
  await tick();
  const before = client.getDetail("net", "peer", instance);
  release(new Uint8Array());
  await loading;
  await tick();
  expect(before.status).toBe("ready");
  expect(before.stats).toBeUndefined();
  expect(client.getDetail("net", "peer", instance).stats?.calls).toBe(0n);
  const missing = fakeRemote({
    query: async () => {
      throw new Failure("not_found", "no such plugin");
    },
  });
  expect((await client.refreshDetail("net", "peer", instance, missing)).status).toBe("not-found");
});

test("pressure from completed commands never evicts an unresolved operation", async () => {
  const client = new PluginsClient();
  const id = new Uint8Array(16).fill(33);
  const lost = fakeRemote({
    command: async () => {
      throw new Uncertain(id, "lost");
    },
    query: async () => {
      throw new Failure("not_found", "no retained operation");
    },
  });
  await client.configure("net", "peer", lost, saveRequest).catch(() => {});
  await tick();
  const refused = fakeRemote({
    command: async () => {
      throw new Failure("forbidden", "denied");
    },
  });
  for (let i = 0; i < 130; i++) {
    await client.restart("net", "peer", refused, `example-${i}`).catch(() => {});
  }
  expect(client.opsForNode("net", "peer").length).toBe(128);
  expect(client.getOp("net", "peer", instance, "configure")?.commandId).toEqual(id);
  expect(client.getOp("net", "peer", instance, "configure")?.phase).toBe("uncertain");
});

test("missing configuration outcomes compare every local value and consume the original edit once", async () => {
  for (const outcome of ["unknown", "accepted", "not_found", "no-id"]) {
    const client = new PluginsClient();
    const key = detailCacheKey("net", "peer", instance);
    const original = makeDetail("r1", 240000).config!;
    client.drafts.update(key, original, "g1", draft("180000"));
    const id = new Uint8Array(outcome === "no-id" ? 0 : 16).fill(12);
    const calls: string[] = [];
    let finish!: (bytes: Uint8Array) => void;
    const remote = fakeRemote({
      command: async (name) => {
        calls.push(name);
        throw new Uncertain(id, "lost");
      },
      outcome: async () => {
        calls.push("outcome");
        const epoch = Uint8Array.of(1);
        if (outcome === "not_found") throw new Failure("not_found", "missing");
        if (outcome === "accepted") return { state: "accepted", epoch, digest: Uint8Array.of(2) };
        return { state: "unknown", epoch };
      },
      query: async (name) => {
        calls.push(name);
        if (name === "plugin.op") throw new Failure("not_found", "missing");
        return new Promise<Uint8Array>((resolve) => {
          finish = resolve;
        });
      },
    });
    await client.configure("net", "peer", remote, saveRequest).catch(() => {});
    await tick();
    expect(calls).toEqual(
      outcome === "no-id"
        ? ["plugin.configure", "plugin.info"]
        : ["plugin.configure", "plugin.op", "outcome", "plugin.info"],
    );
    if (outcome === "accepted") client.drafts.update(key, original, "g1", draft("160000"));
    finish(info("r2", 180000));
    await tick();
    expect(client.getOp("net", "peer", instance, "configure")?.phase).toBe("accepted");
    if (outcome === "accepted") {
      expect(client.drafts.get(key)?.fields).toEqual(draft("160000"));
      expect(client.drafts.get(key)?.base.revision).toBe("r2");
    } else expect(client.drafts.get(key)).toBeUndefined();
  }
});

test("an inherited value cannot confirm an override, and only a removed override confirms reset", async () => {
  const scope = { scope: "session", sessionId: "example" } as const;
  for (const reset of [false, true]) {
    const client = new PluginsClient();
    const key = detailCacheKey("net", "peer", instance, scope);
    const config = makeDetail("r1", 240000).config!;
    Object.assign(config, scope, { parentRevision: "p1" });
    const fields = reset ? ({ compactThreshold: { kind: "unset" } } as const) : draft("180000");
    client.drafts.update(key, config, "g1", fields);
    const latest = makeDetail("r1", 180000);
    Object.assign(latest.config!, scope, { parentRevision: "p2" });
    latest.config!.fields[0]!.localJson = new Uint8Array();
    const remote = fakeRemote({
      command: async () => {
        throw new Uncertain(new Uint8Array(3), "lost");
      },
      query: async () => toBinary(PluginDetailSchema, latest),
    });
    await client
      .configure("net", "peer", remote, {
        ...saveRequest,
        target: scope,
        set: reset ? {} : saveRequest.set,
        unset: reset ? ["compactThreshold"] : [],
      })
      .catch(() => {});
    await tick();
    const op = client.getOp("net", "peer", instance, "configure", scope);
    expect(op?.phase).toBe(reset ? "accepted" : "conflict");
    expect(client.drafts.get(key)?.fields).toEqual(reset ? undefined : fields);
    expect(client.getDetail("net", "peer", instance, scope).detail?.config?.parentRevision).toBe(
      "p2",
    );
  }
});

test("without an operation ID a successful read permits explicit review but never resends", async () => {
  const client = new PluginsClient();
  const key = detailCacheKey("net", "peer", instance);
  client.drafts.update(key, makeDetail("r1", 240000).config!, "g1", draft("180000"));
  const sent: string[] = [];
  let disconnected = true;
  const remote = fakeRemote({
    command: async (name) => {
      sent.push(name);
      throw new Uncertain(new Uint8Array(), "lost");
    },
    query: async () => {
      if (disconnected) throw new Error("offline");
      return info("r1", 240000);
    },
  });
  await client.configure("net", "peer", remote, saveRequest).catch(() => {});
  await client.restart("net", "peer", remote, instance).catch(() => {});
  await tick();
  disconnected = false;
  for (const action of ["configure", "restart"] as const) {
    const opKey = pluginOpKey("net", "peer", instance, action);
    client.acknowledgeReview(opKey);
    expect(client.getOp("net", "peer", instance, action)?.checkStatus).toBe("failed");
    expect((await client.checkOutcome(opKey, remote))?.reviewedState).toBe(true);
    expect(client.getOp("net", "peer", instance, action)?.phase).toBe("uncertain");
    if (action === "configure") {
      await expect(client.configure("net", "peer", remote, saveRequest)).rejects.toThrow(
        "Previous",
      );
    } else {
      await expect(client.restart("net", "peer", remote, instance)).rejects.toThrow("Previous");
    }
    client.acknowledgeReview(opKey);
    expect(client.getOp("net", "peer", instance, action)).toBeUndefined();
  }
  expect(client.drafts.get(key)?.fields).toEqual(draft("180000"));
  expect(sent).toEqual(["plugin.configure", "plugin.restart"]);
});

test("switching saved networks recreates clients with their drafts and original operation locks", async () => {
  const memory = { a: new PluginMemory(), b: new PluginMemory() };
  let active: NativeClient | undefined;
  const select = async (account: keyof typeof memory, identity = "owner") => {
    await active?.close();
    active = new NativeClient(undefined, undefined, { pluginMemory: memory[account] });
    active.plugins.bindIdentity(account, identity);
    return active;
  };
  const first = await select("a");
  const scope = { scope: "session", sessionId: "example" } as const;
  const key = detailCacheKey("a", "peer", instance, scope);
  const base = makeDetail("r1", 240000).config!;
  Object.assign(base, scope, { parentRevision: "p1" });
  first.plugins.drafts.update(key, base, "g1", draft("180000"));
  const pending: ReturnType<PluginRemote["pendingCommands"]> = [];
  const id = new Uint8Array(16).fill(11);
  const lost = new Uint8Array(16).fill(12);
  const checked: Uint8Array[] = [];
  let late!: (value: { accepted: true }) => void;
  const remote = fakeRemote({
    pendingCommands: () => pending,
    command: (name, payload = new Uint8Array()) => {
      pending.push({ id, name, payload, sinceMs: Date.now() });
      return new Promise<{ accepted: true }>((resolve) => {
        late = resolve;
      });
    },
    outcome: async (wire) => {
      checked.push(wire);
      return { state: "unknown", epoch: Uint8Array.of(1) };
    },
    query: async () => info("r1", 240000),
  });
  const waiting = first.plugins.restart("a", "peer", remote, instance).catch((cause) => cause);
  const uncertain = fakeRemote({
    command: async () => {
      throw new Uncertain(lost, "lost");
    },
    outcome: async () => ({ state: "unknown", epoch: Uint8Array.of(1) }),
  });
  await first.plugins.restart("a", "peer", uncertain, "other").catch(() => {});
  await tick();
  const second = await select("b");
  expect((await waiting) instanceof Uncertain).toBe(true);
  expect(second.plugins.drafts.get(key)).toBeUndefined();
  expect(second.plugins.opsForNode("b", "peer").length).toBe(0);
  const otherKey = detailCacheKey("b", "peer", instance, scope);
  second.plugins.drafts.update(otherKey, base, "g1", draft("200000"));
  const back = await select("a");
  const edit = back.plugins.drafts.get(key)!;
  expect(edit.fields).toEqual(draft("180000"));
  expect(sameVersion(edit, { ...base, parentRevision: "p2" }, "g1")).toBe(false);
  late({ accepted: true });
  await tick();
  const op = back.plugins.getOp("a", "peer", instance, "restart");
  expect(op?.phase).toBe("uncertain");
  expect(op?.commandId).toEqual(id);
  expect(back.plugins.getOp("a", "peer", "other", "restart")?.commandId).toEqual(lost);
  await expect(back.plugins.restart("a", "peer", remote, instance)).rejects.toThrow("Previous");
  expect((await back.plugins.checkOutcome(op!.key, remote))?.reviewedState).toBe(true);
  expect(checked).toEqual([id]);
  expect(pending.length).toBe(1);
  await back.forget();
  const forgotten = await select("a");
  expect(forgotten.plugins.drafts.get(key)).toBeUndefined();
  expect(forgotten.plugins.opsForNode("a", "peer").length).toBe(0);
  const other = await select("b");
  expect(other.plugins.drafts.get(otherKey)?.fields).toEqual(draft("200000"));
  const replaced = await select("b", "replacement");
  expect(replaced.plugins.drafts.get(otherKey)).toBeUndefined();
  await replaced.close();
});

test("a later revision after a successful save keeps the draft until explicit review", async () => {
  const client = new PluginsClient();
  const key = detailCacheKey("net", "peer", instance);
  client.drafts.update(key, makeDetail("r1", 240000).config!, "g1", draft("180000"));
  const remote = fakeRemote({
    command: async () => ({
      accepted: true as const,
      result: toBinary(
        ConfiguredPluginSchema,
        create(ConfiguredPluginSchema, { instance, revision: "r2", generation: "g1" }),
      ),
    }),
    query: async () => info("r3", 190000),
  });
  await client.configure("net", "peer", remote, saveRequest);
  await tick();
  const op = client.getOp("net", "peer", instance, "configure");
  expect(op?.phase).toBe("changed");
  expect(client.getDetail("net", "peer", instance).detail?.config?.revision).toBe("r3");
  expect(client.dismissOp("net", "peer", instance, "configure")).toBe(false);
  client.acknowledgeReview(op!.key);
  expect(client.getOp("net", "peer", instance, "configure")).toBeUndefined();
  expect(client.drafts.get(key)?.fields).toEqual(draft("180000"));
  await expect(client.configure("net", "peer", remote, saveRequest)).rejects.toThrow("Review");
});
