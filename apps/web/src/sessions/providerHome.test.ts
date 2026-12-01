import { create } from "@bufbuild/protobuf";
import { ProviderKind, ProviderMoveSourceSchema, ProviderSchema } from "@vandra/app";
import { describe, expect, it } from "vitest";
import {
  everywhere,
  fetchVia,
  type HomeNode,
  networkProviders,
  type Outcome,
  type SaveIO,
  saveAs,
  savePlan,
} from "./providerHome.ts";

const node = (key: string, holds: string[] = [], reachable = true): HomeNode => ({
  key,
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
function fakeNodes(remove: Outcome = { accepted: true }) {
  const sent: string[] = [];
  const down = new Set<string>();
  const io: SaveIO = {
    newId: () => "bbbbbbbbbbbbbbbbbbbbbbbbba",
    reachable: (node) => !down.has(node),
    save: async (node, p) => {
      sent.push(`save ${p.id} on ${node}`);
      return { accepted: true };
    },
    remove: async (node, id) => {
      sent.push(`delete ${id} on ${node}`);
      return remove;
    },
  };
  return { io, sent, down };
}

describe("saveAs", () => {
  const p = "aaaaaaaaaaaaaaaaaaaaaaaaaa";
  const nodes = [node("x", [p]), node("y")];
  const move = savePlan(p, { node: "x" }, { node: "y" }, "x", nodes);
  const onY = "bbbbbbbbbbbbbbbbbbbbbbbbba";

  it("retries source cleanup with a distinct destination identity", async () => {
    const f = fakeNodes({ accepted: false, message: "busy" });
    expect(await saveAs(move, p, nodes, f.io)).toEqual({
      ok: false,
      failure: { rejected: "busy" },
    });
    // The form is gone; a new one moves it again.
    const g = fakeNodes();
    expect(await saveAs(move, p, nodes, g.io)).toEqual({ ok: true, id: onY });
    expect([...f.sent, ...g.sent]).toEqual([
      `save ${onY} on y`,
      `delete ${p} on x`,
      `save ${onY} on y`,
      `delete ${p} on x`,
    ]);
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

  it("sends no delete to a source lost while the destination saves", async () => {
    const f = fakeNodes();
    const save = f.io.save;
    f.io.save = (n, q) => {
      f.down.add("x");
      return save(n, q);
    };
    expect(await saveAs(move, p, nodes, f.io)).toEqual({
      ok: false,
      failure: { unreachable: "x" },
    });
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

it("publishes a distinct partial move and conditionally cleans its source", async () => {
  const f = fakeNodes();
  const source = create(ProviderMoveSourceSchema, {
    node: "x",
    id: "old",
    revision: { updatedMs: 1n, keyVersion: "synthetic-version" },
  });
  const nodes = [node("x", ["old"]), node("y", ["new"])];
  const plan = savePlan("new", { node: "y" }, everywhere, "y", nodes);
  expect(await saveAs(plan, "new", nodes, f.io, source)).toEqual({ ok: true, id: "new" });
  expect(f.sent).toEqual(["save new on y", "delete old on x"]);
  const blocked = fakeNodes({ accepted: false, message: "provider changed" });
  expect(await saveAs(plan, "new", nodes, blocked.io, source)).toEqual({
    ok: false,
    failure: { rejected: "provider changed" },
  });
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
