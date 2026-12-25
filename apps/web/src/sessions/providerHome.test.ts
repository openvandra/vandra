import { create } from "@bufbuild/protobuf";
import { AgentSchema, ProviderKind, ProviderSchema } from "@vandra/app";
import { describe, expect, it } from "vitest";
import {
  agentAccountMachines,
  everywhere,
  fetchVia,
  type HomeNode,
  networkProviders,
  resolveAgentAccountHome,
  type SaveIO,
  saveAs,
  savePlan,
} from "./providerHome.ts";

const node = (key: string, holds: string[] = [], reachable = true): HomeNode => ({
  key,
  node: `node-${key}`,
  name: key.toUpperCase(),
  reachable,
  holds: new Set(holds),
  locals: new Map(holds.map((id) => [id, { updatedMs: 1n, keyVersion: "synthetic-version" }])),
});

describe("savePlan", () => {
  it("saves a provider kept on one machine through that machine's Node", () => {
    const nodes = [node("a"), node("x", ["p"])];
    expect(savePlan("p", { node: "x" }, everywhere, "a", nodes)).toEqual({
      kind: "save",
      via: "x",
      local: false,
      needsKey: false,
    });
    expect(savePlan("p", everywhere, { node: "x" }, "a", nodes)).toEqual({
      kind: "save",
      via: "x",
      local: true,
      needsKey: false,
    });
  });

  it("moves a key between machines only when it is entered again", () => {
    const nodes = [node("x", ["p"]), node("y")];
    expect(savePlan("p", { node: "x" }, { node: "y" }, "x", nodes)).toEqual({
      kind: "move",
      from: "x",
      to: "y",
      needsKey: true,
    });
    // Shared, but not yet on the machine to keep it.
    expect(savePlan("p", everywhere, { node: "y" }, "x", nodes)).toMatchObject({ needsKey: true });
  });

  it("names the machine that cannot be reached instead of saving elsewhere", () => {
    const nodes = [node("a", ["p"]), node("x", ["p"], false), node("y")];
    expect(savePlan("p", everywhere, { node: "x" }, "a", nodes)).toEqual({
      kind: "unreachable",
      node: "x",
    });
    expect(savePlan("p", { node: "x" }, everywhere, "a", nodes)).toEqual({
      kind: "unreachable",
      node: "x",
    });
    expect(savePlan("p", { node: "x" }, { node: "y" }, "a", nodes)).toEqual({
      kind: "unreachable",
      node: "x",
    });
  });

  it("saves a shared provider through another Node that has it", () => {
    const nodes = [node("a", ["p"], false), node("b"), node("c", ["p"])];
    expect(savePlan("p", everywhere, everywhere, "a", nodes)).toMatchObject({ via: "c" });
    expect(savePlan(undefined, everywhere, everywhere, "a", nodes)).toMatchObject({
      via: "b",
      needsKey: true,
    });
  });
});

describe("networkProviders", () => {
  const p = (id: string, local = false, kind = ProviderKind.ENDPOINT) =>
    create(ProviderSchema, { id, name: id, kind, local });

  it("lists each machine's local providers, and a shared one once, over a stale copy", () => {
    const { providers, owners } = networkProviders(
      [
        ["x", [p("s"), p("lx", true), p("bx", false, ProviderKind.BRIDGE)]],
        ["a", [p("s"), p("la", true), p("lx")]],
      ],
      "a",
    );
    expect(providers.map((q) => q.id).sort()).toEqual(["la", "lx", "s"]);
    expect([...owners].sort()).toEqual([
      ["la", "a"],
      ["lx", "x"],
    ]);
  });
});

// fakeNodes are Nodes that answer saves and deletes, deletes as answered,
// and log what each was sent.
function fakeNodes() {
  const sent: string[] = [];
  const down = new Set<string>();
  const io: SaveIO = {
    newId: () => "bbbbbbbbbbbbbbbbbbbbbbbbba",
    reachable: (node) => !down.has(node),
    save: async (node, p) => {
      sent.push(`save ${p.id} on ${node}`);
      return { accepted: true };
    },
  };
  return { io, sent, down };
}

describe("saveAs", () => {
  const p = "aaaaaaaaaaaaaaaaaaaaaaaaaa";
  const nodes = [node("x", [p]), node("y")];
  const move = savePlan(p, { node: "x" }, { node: "y" }, "x", nodes);
  const onY = "bbbbbbbbbbbbbbbbbbbbbbbbba";

  it("leaves source cleanup to the destination Node", async () => {
    const f = fakeNodes();
    expect(await saveAs(move, p, nodes, f.io)).toEqual({ ok: true, id: onY });
    expect(f.sent).toEqual([`save ${onY} on y`]);
  });

  it("lets the Node withdraw shared copies when a provider becomes local", async () => {
    const shared = [node("x", [p]), node("y", [p])].map((n) => ({
      ...n,
      locals: new Map(),
    }));
    const f = fakeNodes();
    const plan = savePlan(p, everywhere, { node: "y" }, "x", shared);
    expect(await saveAs(plan, p, shared, f.io)).toEqual({ ok: true, id: p });
    expect(f.sent).toEqual([`save ${p} on y`]);
  });

  it("finishes the intent if the source disconnects while the destination saves", async () => {
    const f = fakeNodes();
    const save = f.io.save;
    f.io.save = (n, q) => {
      f.down.add("x");
      return save(n, q);
    };
    expect(await saveAs(move, p, nodes, f.io)).toEqual({ ok: true, id: onY });
    expect(f.sent).toEqual([`save ${onY} on y`]);
  });
});

describe("fetchVia", () => {
  it("lists models only through the machine that saves", () => {
    const nodes = [node("a", ["p"]), node("x", ["p"]), node("y", [], false)];
    expect(fetchVia(savePlan("p", everywhere, { node: "y" }, "a", nodes), "p", nodes)).toBe(
      undefined,
    );
    expect(fetchVia(savePlan("p", { node: "x" }, { node: "a" }, "a", nodes), "p", nodes)).toEqual({
      node: "a",
      holds: false,
    });
    expect(fetchVia(savePlan("p", everywhere, { node: "x" }, "a", nodes), "p", nodes)).toEqual({
      node: "x",
      holds: true,
    });
  });
});

it("converts a partial move to shared without orchestrating cleanup", async () => {
  const f = fakeNodes();
  const nodes = [node("x", ["old"], false), node("y", ["new"])];
  const plan = savePlan("new", { node: "y" }, everywhere, "y", nodes);
  expect(await saveAs(plan, "new", nodes, f.io)).toEqual({ ok: true, id: "new" });
  expect(f.sent).toEqual(["save new on y"]);
});

it("requests session mapping only for an old copy present on the destination", async () => {
  const f = fakeNodes();
  const sent: unknown[] = [];
  f.io.save = async (_n, p) => {
    sent.push(p);
    return { accepted: true };
  };
  const nodes = [node("x", ["old"]), node("y", ["old"])];
  const plan = savePlan("old", { node: "x" }, { node: "y" }, "x", nodes);
  await saveAs(plan, "old", nodes, f.io);
  expect(sent[0]).toMatchObject({
    id: "bbbbbbbbbbbbbbbbbbbbbbbbba",
    movedFrom: "old",
    local: true,
  });
});

describe("agentAccountMachines", () => {
  const agyOn = create(AgentSchema, { id: "agy-acp", agentAccounts: true });
  const agyOff = create(AgentSchema, { id: "agy-acp", agentAccounts: false });
  const machines = [
    { key: "win", agents: [agyOff] },
    { key: "mac", agents: [agyOn] },
    { key: "linux", agents: [agyOn] },
  ];

  it("lists only machines supporting local accounts for the agent and defaults to selected when eligible", () => {
    const eligible = agentAccountMachines(machines, "agy-acp");
    expect(eligible.map((m) => m.key)).toEqual(["mac", "linux"]);
    expect(resolveAgentAccountHome(eligible, undefined, "linux")).toEqual({ node: "linux" });
    expect(resolveAgentAccountHome(eligible, undefined, "win")).toEqual({ node: "mac" });
  });

  it("picks the single eligible machine directly when only one supports local accounts", () => {
    const eligible = agentAccountMachines([machines[0]!, machines[1]!], "agy-acp");
    expect(eligible.map((m) => m.key)).toEqual(["mac"]);
    expect(resolveAgentAccountHome(eligible, undefined, "win")).toEqual({ node: "mac" });
  });

  it("returns undefined when no machine is eligible and switches to the default eligible machine when machines arrive later", () => {
    // Initially empty (or only unsupported entry machine): cannot save.
    const empty = agentAccountMachines([machines[0]!], "agy-acp");
    expect(resolveAgentAccountHome(empty, undefined, "win")).toBeUndefined();
    expect(resolveAgentAccountHome(empty, { node: "win" }, "win")).toBeUndefined();

    // Multiple eligible machines arrive later: never stays stuck on unsupported entry machine "win".
    const arrived = agentAccountMachines(machines, "agy-acp");
    expect(resolveAgentAccountHome(arrived, { node: "win" }, "win")).toEqual({ node: "mac" });
    expect(resolveAgentAccountHome(arrived, undefined, "linux")).toEqual({ node: "linux" });
  });

  it("falls back to the default eligible machine if the chosen machine loses support", () => {
    const bsd = { key: "bsd", agents: [agyOn] };
    const afterLoss = agentAccountMachines([machines[0]!, machines[2]!, bsd], "agy-acp");
    expect(resolveAgentAccountHome(afterLoss, { node: "mac" }, "win")).toEqual({ node: "linux" });
    expect(resolveAgentAccountHome(afterLoss, { node: "mac" }, "bsd")).toEqual({ node: "bsd" });
  });

  it("preserves an explicit valid choice when additional eligible machines arrive later", () => {
    const initial = agentAccountMachines([machines[0]!, machines[1]!], "agy-acp");
    const picked = resolveAgentAccountHome(initial, { node: "mac" }, "linux");
    expect(picked).toEqual({ node: "mac" });

    // Even when selected ("linux") and another machine arrive later, user's valid pick ("mac") is preserved.
    const bsd = { key: "bsd", agents: [agyOn] };
    const later = agentAccountMachines([machines[0]!, machines[1]!, machines[2]!, bsd], "agy-acp");
    expect(resolveAgentAccountHome(later, picked, "linux")).toEqual({ node: "mac" });
  });
});
