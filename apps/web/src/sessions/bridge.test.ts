import { create } from "@bufbuild/protobuf";
import {
  AgentSchema,
  EngineProtection,
  EngineSchema,
  ExitEnginesSchema,
  ModelSchema,
  ProviderKind,
  ProviderLimitsSchema,
  ProviderSchema,
} from "@vandra/app";
import { describe, expect, it } from "vitest";
import { bridgeLimits, bridgeModel, bridgeOf, bridgeSource, engineSources } from "./bridge.ts";
import {
  agentGroups,
  bridgeGroups,
  bridgeValue,
  chosenBridgeGroup,
  customTarget,
  fromBridgeValue,
} from "./ModelPicker.tsx";
import { maskedGroup } from "./modelPickerMask.tsx";
import { modelsWith } from "./providers.ts";
import { askEngines, exitMachine, exitProtection } from "./useBridging.ts";

const bridge = create(ProviderSchema, {
  id: "r",
  name: "Tower · Codex",
  kind: ProviderKind.BRIDGE,
  node: "n2",
  engine: "codex",
});
const relay = create(ProviderSchema, {
  id: "e",
  name: "Relay",
  kind: ProviderKind.ENDPOINT,
  dialects: ["anthropic.messages"],
});
const model = (id: string, family = "", efforts = [] as string[]) =>
  create(ModelSchema, { id, name: id, family, efforts: efforts.map((id) => ({ id, name: id })) });

const codex = create(EngineSchema, {
  agent: "codex",
  name: "Codex",
  models: [
    model(""),
    model("mini", "gpt-mini"),
    model("other"),
    model("gpt", "gpt-mini", ["high"]),
  ],
  providers: [
    { id: "or", name: "OpenRouter", kind: ProviderKind.ENDPOINT, models: ["z/b", "a/c"] },
  ],
});

describe("bridges", () => {
  it("uses the lender's efforts and default without borrowing them for bare provider ids", () => {
    const offered = model("foreign", "", ["persistent", "minimal"]);
    offered.defaultEffort = "persistent";
    const machines = [
      {
        node: "exit:e",
        engines: [
          create(EngineSchema, {
            agent: "lender",
            models: [offered],
            catalog: [offered],
            providers: [{ id: "bare", models: ["foreign"] }],
          }),
        ],
      },
    ];
    const own = { node: "exit:e", engine: "lender", engineProvider: "" };
    expect(bridgeModel(machines, own, "foreign")).toEqual(offered);
    expect(bridgeModel(machines, { ...own, engineProvider: "bare" }, "foreign")).toBeUndefined();
    const groups = bridgeGroups(
      machines.map((m) => ({ ...m, name: "Lender", limits: new Map(), known: true })),
    );
    expect(groups[0]?.models[0]?.defaultEffort).toBe("persistent");
    expect(groups[1]?.models[0]?.efforts).toBeUndefined();
    machines[0]!.engines[0]!.models.unshift(
      create(ModelSchema, {
        name: "Default",
        standsFor: offered.name,
        efforts: offered.efforts,
        defaultEffort: "minimal",
      }),
    );
    machines[0]!.engines[0]!.catalog = machines[0]!.engines[0]!.models;
    const defaults = bridgeGroups(
      machines.map((m) => ({ ...m, name: "Lender", limits: new Map(), known: true })),
    );
    const named = defaults[0]!.models.find((m) => fromBridgeValue(m.id)?.model === offered.id);
    expect(named?.defaultEffort).toBe("persistent");
    expect(defaults[0]?.models[0]?.defaultEffort).toBe("minimal");
  });

  it("inherits named models in catalog order without offering a disabled own sign-in", () => {
    const catalog = [
      create(ModelSchema, { name: "Default", standsFor: "Opus 5.5" }),
      create(ModelSchema, { id: "opus", name: "Opus 5.5", family: "opus" }),
      create(ModelSchema, { id: "sonnet", name: "Sonnet 4.6", family: "sonnet" }),
    ];
    for (const own of [true, false]) {
      const engine = create(EngineSchema, {
        agent: "claude",
        catalog,
        models: own ? catalog : [],
        providers: [{ id: "account", kind: ProviderKind.ACCOUNT }],
      });
      const { agent, providers } = engineSources(engine);
      expect(agent.ownOff).toBe(!own);
      expect(modelsWith(agent, providers[0])).toEqual(catalog.slice(1));
      expect(modelsWith(agent, undefined)).toEqual(catalog);
    }
  });

  it("uses the information an older Node can supply", () => {
    const engine = create(EngineSchema, {
      agent: "claude",
      models: [model(""), model("opus")],
      providers: [{ id: "account", kind: ProviderKind.ACCOUNT }],
    });
    let sources = engineSources(engine);
    expect(sources.agent.ownOff).toBe(false);
    expect(modelsWith(sources.agent, sources.providers[0]).map((m) => m.id)).toEqual(["opus"]);
    engine.models = [];
    engine.providers[0]!.models = ["sonnet", "opus"];
    sources = engineSources(engine);
    expect(sources.agent.ownOff).toBe(true);
    expect(modelsWith(sources.agent, sources.providers[0]).map((m) => m.name)).toEqual([
      "opus",
      "sonnet",
    ]);
    // Named as this machine's same agent names them.
    const known = create(AgentSchema, {
      id: "claude",
      models: [
        create(ModelSchema, { name: "Default", standsFor: "Opus 5.5" }),
        create(ModelSchema, { id: "opus", name: "Opus 5.5" }),
        create(ModelSchema, { id: "sonnet", name: "Sonnet 4.6" }),
      ],
    });
    sources = engineSources(engine, known);
    expect(sources.agent.ownOff).toBe(true);
    expect(modelsWith(sources.agent, sources.providers[0]).map((m) => m.name)).toEqual([
      "Opus 5.5",
      "Sonnet 4.6",
    ]);
  });

  it("keeps an empty answering catalog even if the same agent has local models", () => {
    const engine = create(EngineSchema, {
      agent: "pi",
      providers: [{ id: "relay", kind: ProviderKind.ENDPOINT }],
    });
    const known = create(AgentSchema, {
      id: "pi",
      models: [{ id: "hidden/model", name: "Hidden Model" }],
    });
    const { agent, providers } = engineSources(engine, known);
    expect(agent.ownOff).toBe(true);
    expect(modelsWith(agent, providers[0])).toEqual([]);
  });

  it("is a bridge's agent and provider, and no other provider's", () => {
    expect(bridgeOf([bridge, relay], "r")).toEqual({
      node: "n2",
      engine: "codex",
      engineProvider: "",
    });
    expect(bridgeOf([bridge, relay], "e")).toBeUndefined();
    expect(bridgeOf([bridge, relay], "")).toBeUndefined();
  });

  it("lists each machine's engines, and picks a bridge to one", () => {
    const groups = bridgeGroups(
      [{ node: "n2", name: "Tower", engines: [codex], limits: new Map(), known: true }],
      { bridge: { node: "n2", engine: "codex", engineProvider: "or" }, model: "x/typed" },
    );
    expect(groups.map((g) => [g.place, g.section, g.label, g.models.map((m) => m.label)])).toEqual([
      ["n2", "Codex", "Codex", ["Default", "mini", "gpt", "other"]],
      ["n2", "Codex", "OpenRouter", ["x/typed", "a/c", "z/b"]],
    ]);
    // Models under their families, the default first and those of none last.
    expect(groups[0]!.models.map((m) => m.section)).toEqual([
      undefined,
      "GPT Mini",
      "GPT Mini",
      "Other",
    ]);
    // The model the session is on, no longer offered, is seen but not picked.
    expect(groups[1]!.models.filter((m) => m.disabled).map((m) => m.label)).toEqual(["x/typed"]);
    expect(groups[1]!.models.some((m) => m.section)).toBe(false);
    const gpt = groups[0]!.models.find((m) => m.label === "gpt");
    expect(gpt?.defaultEffort).toBe("");
    expect(gpt?.efforts?.map((e) => e.value)).toEqual(["", "high"]);
    expect(groups[1]!.models.some((m) => m.efforts)).toBe(false);
    const picked = groups[1]!.models.find((m) => m.label === "a/c")!.id;
    expect(fromBridgeValue(picked)).toEqual({
      bridge: { node: "n2", engine: "codex", engineProvider: "or" },
      model: "a/c",
    });
    expect(
      fromBridgeValue(bridgeValue({ node: "n2", engine: "codex", engineProvider: "" }, "gpt")),
    ).toEqual({ bridge: { node: "n2", engine: "codex", engineProvider: "" }, model: "gpt" });
    expect(fromBridgeValue("claude\u0002\u0000opus")).toBeUndefined();
  });

  it("shows only the route a session takes to its own agent on its own machine", () => {
    const agent = create(AgentSchema, {
      id: "codex",
      ownProvidersSupported: true,
      ownProviders: [{ id: "route", name: "Studio plan", models: ["gpt"] }],
    });
    const machines = [
      {
        node: "n2",
        name: "Tower",
        engines: [codex],
        agents: [agent],
        limits: new Map(),
        known: true,
      },
    ];
    const own = { node: "n2", engine: "codex", engineProvider: "" };
    const groups = bridgeGroups(machines, { bridge: own, model: "gpt" }, [agent], "codex", "n2");
    expect(groups.map((g) => g.label)).toEqual(["Codex"]);
    const gpt = groups[0]!.models.find((m) => m.id === bridgeValue(own, "gpt"));
    expect([gpt?.badge, gpt?.disabled, gpt?.efforts?.map((e) => e.value)]).toEqual([
      "Studio plan",
      undefined,
      ["", "high"],
    ]);
    expect(groups[0]!.models.some((m) => m.id === bridgeValue(own, "mini"))).toBe(true);
    const or = { ...own, engineProvider: "or" };
    const viaOr = bridgeGroups(machines, { bridge: or, model: "a/c" }, [agent], "codex", "n2");
    expect(viaOr.map((g) => g.label)).toEqual(["OpenRouter"]);
    // Not on it, its own agent here is the direct choices only.
    expect(bridgeGroups(machines, undefined, [agent], "codex", "n2")).toEqual([]);
  });

  it("names a bridge not yet listed as its machine's mirror does", () => {
    const remote = create(AgentSchema, {
      id: "codex",
      name: "Codex",
      account: { label: "ChatGPT Plus" },
      models: [create(ModelSchema, { name: "Default", standsFor: "Mini" })],
    });
    const machine = { agents: [remote], providers: [relay], known: false };
    const own = { node: "n2", engine: "codex", engineProvider: "" };
    const group = chosenBridgeGroup(own, "", "Tower · codex", [], machine);
    expect([group.section, group.label, group.models[0]?.label]).toEqual([
      "Codex",
      "ChatGPT Plus",
      "Mini",
    ]);
    // A provider's default is no model of its own.
    const viaRelay = bridgeSource({ ...own, engineProvider: relay.id }, "", machine);
    expect([viaRelay.provider, viaRelay.model]).toEqual(["Relay", undefined]);
    // Not mirrored: the name it was kept under.
    expect(chosenBridgeGroup(own, "", "Tower · codex", []).label).toBe("Tower · codex");
  });

  it("names an agent's own sign-in as its machine does, else by the agent", () => {
    const signedIn = create(AgentSchema, { id: "codex", account: { label: "ChatGPT Plus" } });
    const machine = { node: "n2", name: "Tower", engines: [codex], limits: new Map(), known: true };
    expect(bridgeGroups([{ ...machine, agents: [signedIn] }])[0]?.label).toBe("ChatGPT Plus");
    expect(bridgeGroups([machine])[0]?.label).toBe("Codex");
  });

  it("takes no typed model id for a machine's agent: a bridge runs only what it offers", () => {
    const [own, viaOr] = bridgeGroups([
      { node: "n2", name: "Tower", engines: [codex], limits: new Map(), known: true },
    ]);
    const here = { agent: "claude", provider: "" };
    expect(customTarget({ group: own!.id }, here)).toBe(undefined);
    expect(customTarget({ group: viaOr!.id }, here)).toBe(undefined);
    const bridge = { node: "n3", engine: "claude", engineProvider: "p" };
    expect(customTarget({ group: bridgeValue(bridge, "x") }, here)).toBe(undefined);
    expect(customTarget({}, { bridge })).toBe(undefined);
  });

  it("names the bridge chosen by this machine's agent, warning only once its machine has answered", () => {
    const claude = create(AgentSchema, {
      id: "claude",
      models: [create(ModelSchema, { id: "opus", name: "Opus 5.5" })],
    });
    const on = { node: "n2", engine: "claude", engineProvider: "acct" };
    const group = chosenBridgeGroup(on, "opus", "Tower · Claude Code", [claude], {
      known: true,
    });
    expect(group.label).toBe("Tower · Claude Code");
    expect(group.models).toEqual([
      { id: bridgeValue(on, "opus"), label: "Opus 5.5", disabled: true },
    ]);
    // Not yet listed: the choice stands, unwarned.
    expect(
      chosenBridgeGroup(on, "opus", "Tower", [claude], { known: false }).models[0]?.disabled,
    ).toBe(false);
    // A model this machine does not know keeps its id.
    expect(
      chosenBridgeGroup(on, "opus-x", "Tower", [claude], { known: true }).models[0]?.label,
    ).toBe("opus-x");
  });

  it("shows an Exit's plan as the Network listed it, and nothing known before", () => {
    const own = create(ProviderLimitsSchema, { provider: "home:claude" });
    const listed = create(ExitEnginesSchema, {
      exitId: "x1",
      engines: { engines: [codex], limits: [own] },
    });
    const exit = exitMachine("x1", "Lender", listed);
    expect(exit.known).toBe(true);
    expect(
      bridgeLimits(exit.limits, { node: exit.node, engine: "claude", engineProvider: "" }),
    ).toBe(own);
    const unlisted = exitMachine("x1", "Lender");
    expect([unlisted.known, unlisted.engines, unlisted.limits.size]).toEqual([false, [], 0]);
  });

  it("reads a bridge's plan from what its answering machine saw", () => {
    const account = create(ProviderLimitsSchema, { provider: "acct" });
    const own = create(ProviderLimitsSchema, { provider: "home:claude" });
    const seen = new Map([
      ["acct", account],
      ["home:claude", own],
    ]);
    expect(bridgeLimits(seen, { node: "n2", engine: "claude", engineProvider: "acct" })).toBe(
      account,
    );
    expect(bridgeLimits(seen, { node: "n2", engine: "claude", engineProvider: "" })).toBe(own);
    expect(
      bridgeLimits(seen, { node: "n2", engine: "claude", engineProvider: "relay" }),
    ).toBeUndefined();
  });

  it("keeps bridges off the agent's own sources", () => {
    const agent = create(AgentSchema, {
      id: "claude",
      models: [model(""), model("opus")],
      providerDialects: ["anthropic.messages"],
    });
    const groups = agentGroups(
      agent,
      [bridge, relay],
      { provider: "", model: "", effort: "" },
      false,
    );
    expect(groups.map((g) => g.label)).toEqual(["claude's own configuration", "Relay"]);
  });
});

describe("asking machines for their engines", () => {
  it("gives each answer, none for a machine that fails or is late, and ends", async () => {
    // Engines { engines: [{ agent: "x" }] }
    const answer = new Uint8Array([0x0a, 0x03, 0x0a, 0x01, 0x78]);
    const given = new Map<string, string[]>();
    await askEngines(
      [
        { key: "up", client: { query: () => Promise.resolve(answer) } },
        { key: "down", client: { query: () => Promise.reject(new Error("gone")) } },
        { key: "stuck", client: { query: () => new Promise<Uint8Array>(() => {}) } },
      ],
      (key, engines) =>
        given.set(
          key,
          engines.map((e) => e.agent),
        ),
      20,
    );
    expect(Object.fromEntries(given)).toEqual({ up: ["x"], down: [], stuck: [] });
  });
});

it("expires per-engine reports without removing older offers", () => {
  const now = 100_000_000;
  expect(exitProtection(EngineProtection.STANDARD, now, now)).toBe("standard");
  expect(exitProtection(EngineProtection.PROTECTED_EPHEMERAL, now, now)).toBe(
    "protected_ephemeral",
  );
  expect(exitProtection(EngineProtection.UNSPECIFIED, now, now)).toBe("unverified");
  expect(exitProtection(EngineProtection.AT_REST_SEALED, now, now, true)).toBe(
    "plaintext_fallback",
  );
  expect(exitProtection(EngineProtection.STANDARD, undefined, now, true)).toBe("unverified");
  const standard = (fetched?: number) => exitProtection(EngineProtection.STANDARD, fetched, now);
  expect(standard()).toBe("unverified");
  expect(standard(now - 120_000)).toBe("standard");
  expect(standard(now - 299_999)).toBe("standard");
  expect(standard(now - 300_000)).toBe("unverified");
  expect(standard(now + 86_400_000)).toBe("standard");
  expect(standard(now + 86_400_001)).toBe("unverified");
});

it("keeps the plaintext fallback and process warnings when hiding an Exit", () => {
  const now = 5000;
  const [group] = bridgeGroups(
    [
      {
        node: "exit:e",
        name: "Sample",
        engines: [
          create(EngineSchema, {
            agent: "lender",
            protection: EngineProtection.AT_REST_SEALED,
            plaintextFallback: true,
            models: [{ id: "sample", name: "Model" }],
          }),
        ],
        fetchedMs: now,
        limits: new Map(),
        known: true,
      },
    ],
    undefined,
    [],
    "",
    "",
    now,
  );
  const masked = maskedGroup(group!, "Sample");
  expect(masked.subtitle).toBe(String(group!.subtitle).replace("Sample", "***"));
  expect(masked.subtitle).toContain("plaintext");
});

it("masks a machine even when its name is also part of the location prefix", () => {
  const group = { id: "local", label: "Local", models: [], place: "here" };
  const hidden = (name: string) => maskedGroup({ ...group, subtitle: `On ${name}` }, name).subtitle;
  expect(hidden("On")).toBe(hidden("Sample"));
});
