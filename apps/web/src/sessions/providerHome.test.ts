import { create } from "@bufbuild/protobuf";
import { ProviderKind, ProviderSchema } from "@vandra/app";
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
  undoMove,
} from "./providerHome.ts";

const node = (key: string, holds: string[] = [], reachable = true): HomeNode => ({
  key,
  name: key.toUpperCase(),
  reachable,
  holds: new Set(holds),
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

// fakeNodes are Nodes that answer saves and deletes, each the answer given
// for it, and log what each was sent.
function fakeNodes(answers: { remove?: Outcome } = {}) {
  const sent: string[] = [];
  const down = new Set<string>();
  let ids = 0;
  const io: SaveIO = {
    reachable: (node) => !down.has(node),
    save: async (node, p) => {
      sent.push(`save ${p.id} on ${node}`);
      return { accepted: true };
    },
    remove: async (node, id) => {
      sent.push(`delete ${id} on ${node}`);
      return answers.remove ?? { accepted: true };
    },
    newId: () => `new${++ids}`,
  };
  return { io, sent, down };
}

describe("saveAs", () => {
  const nodes = [node("x", ["p"]), node("y")];
  const move = savePlan("p", { node: "x" }, { node: "y" }, "x", nodes);

  it("finishes a move left half done without saving the provider twice", async () => {
    const f = fakeNodes({ remove: { accepted: false, message: "busy" } });
    const first = await saveAs(move, "p", undefined, f.io);
    expect(first).toMatchObject({ ok: false, failure: { rejected: "busy" } });
    const moved = first.ok ? undefined : first.moved;
    expect(moved).toEqual({ from: "x", to: "y", id: "p", moved: "new1" });
    const g = fakeNodes();
    expect(await saveAs(move, "p", moved, g.io)).toEqual({ ok: true, id: "new1" });
    expect([...f.sent, ...g.sent]).toEqual([
      "save new1 on y",
      "delete p on x",
      "save new1 on y",
      "delete p on x",
    ]);
  });

  it("keeps a half-done move until it is finished or undone", async () => {
    const all = [...nodes, node("z")];
    const f = fakeNodes({ remove: { accepted: false, message: "busy" } });
    const first = await saveAs(move, "p", undefined, f.io);
    const pending = first.ok ? undefined : first.moved;
    // Another destination, or saving it where it was, sends nothing.
    for (const to of [{ node: "z" }, { node: "x" }]) {
      const other = await saveAs(savePlan("p", { node: "x" }, to, "x", all), "p", pending, f.io);
      expect(other).toEqual({ ok: false, failure: { moving: "y" }, moved: pending });
    }
    const g = fakeNodes();
    expect(await saveAs(move, "p", pending, g.io)).toEqual({ ok: true, id: "new1" });
    expect([...f.sent, ...g.sent]).toEqual([
      "save new1 on y",
      "delete p on x",
      "save new1 on y",
      "delete p on x",
    ]);
    const h = fakeNodes();
    expect(await undoMove(pending!, h.io)).toEqual({ ok: true });
    expect(h.sent).toEqual(["delete new1 on y"]);
  });

  it("sends no delete to a source lost while the destination saves", async () => {
    const f = fakeNodes();
    const save = f.io.save;
    f.io.save = (n, p) => {
      f.down.add("x");
      return save(n, p);
    };
    const out = await saveAs(move, "p", undefined, f.io);
    expect(out).toMatchObject({
      ok: false,
      failure: { unreachable: "x" },
      moved: { moved: "new1" },
    });
    expect(f.sent).toEqual(["save new1 on y"]);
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
