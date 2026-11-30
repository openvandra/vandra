import { create } from "@bufbuild/protobuf";
import { ProviderKind, ProviderSchema } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { everywhere, type HomeNode, networkProviders, savePlan } from "./providerHome.ts";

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
