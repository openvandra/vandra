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
  const onY = p;

  it("finishes a move left half done over the same copy, from nothing kept", async () => {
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

  it("deletes what a move half done left, moving elsewhere or saving back", async () => {
    const f = fakeNodes({ accepted: false, message: "busy" });
    await saveAs(move, p, nodes, f.io);
    // As mirrored after: the copy on y, the provider still on x.
    const after = [node("x", [p]), node("y", [onY]), node("z")];
    const onZ = p;
    const g = fakeNodes();
    const toZ = savePlan(p, { node: "x" }, { node: "z" }, "x", after);
    expect(await saveAs(toZ, p, after, g.io)).toEqual({ ok: true, id: onZ });
    expect(g.sent).toEqual([`save ${onZ} on z`, `delete ${p} on x`, `delete ${onY} on y`]);
    // Saved back where it was instead; y out of reach leaves it to a retry.
    const h = fakeNodes();
    h.down.add("y");
    const back = savePlan(p, { node: "x" }, { node: "x" }, "x", after);
    expect(await saveAs(back, p, after, h.io)).toEqual({
      ok: false,
      failure: { unreachable: "y" },
    });
    h.down.delete("y");
    expect(await saveAs(back, p, after, h.io)).toEqual({ ok: true, id: p });
    expect(h.sent).toEqual([`save ${p} on x`, `save ${p} on x`, `delete ${onY} on y`]);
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

it("cleans stale local copies conditionally before publishing a partial move as shared", async () => {
  const nodes = [node("x", ["p"]), node("y", ["p"])];
  const f = fakeNodes();
  const seen: unknown[] = [];
  const save = f.io.save;
  const remove = f.io.remove;
  f.io.save = (n, p) => {
    seen.push(["save", n, p.local]);
    return save(n, p);
  };
  f.io.remove = (n, id, expected, shared) => {
    seen.push(["delete", n, expected, shared]);
    return remove(n, id, expected, shared);
  };
  const plan = savePlan("p", { node: "y" }, everywhere, "y", nodes);
  expect(await saveAs(plan, "p", nodes, f.io)).toEqual({ ok: true, id: "p" });
  expect(seen).toEqual([
    ["save", "y", true],
    ["delete", "x", { updatedMs: 1n, keyVersion: "synthetic-version" }, true],
    ["save", "y", false],
  ]);
  const blocked = fakeNodes({ accepted: false, message: "provider changed" });
  const local: boolean[] = [];
  const write = blocked.io.save;
  blocked.io.save = (n, p) => {
    local.push(p.local);
    return write(n, p);
  };
  expect(await saveAs(plan, "p", nodes, blocked.io)).toEqual({
    ok: false,
    failure: { rejected: "provider changed" },
  });
  expect(local).toEqual([true]);
});

it("can publish later after disconnecting between cleanup and publication", async () => {
  const nodes = [node("x", ["p"]), node("y", ["p"])];
  const f = fakeNodes();
  const remove = f.io.remove;
  f.io.remove = async (...args) => {
    const out = await remove(...args);
    f.down.add("y");
    return out;
  };
  const plan = savePlan("p", { node: "y" }, everywhere, "y", nodes);
  expect(await saveAs(plan, "p", nodes, f.io)).toEqual({
    ok: false,
    failure: { unreachable: "y" },
  });
  f.down.clear();
  expect(await saveAs(plan, "p", [node("x"), node("y", ["p"])], f.io)).toEqual({
    ok: true,
    id: "p",
  });
  expect(f.sent).toEqual(["save p on y", "delete p on x", "save p on y"]);
});
