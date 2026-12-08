import { create } from "@bufbuild/protobuf";
import {
  AgentRestrictionsSchema,
  AgentSchema,
  AgentUse,
  EngineSchema,
  ProviderKind,
  ProviderSchema,
  SessionSchema,
  SessionState,
} from "@vandra/app";
import { describe, expect, it } from "vitest";
import {
  confirms,
  move,
  type QuotaExit,
  type QuotaNode,
  quotaTabs,
  targets,
} from "./quotaSources.ts";

const now = Date.UTC(2026, 0, 10);
const claude = create(AgentSchema, {
  id: "claude",
  name: "Claude Code",
  providerDialects: ["anthropic.messages"],
  claudeAccount: true,
});
const codex = create(AgentSchema, {
  id: "codex",
  name: "Codex",
  providerDialects: ["openai.responses"],
});
const agy = create(AgentSchema, {
  id: "agy",
  name: "Antigravity",
  restrictions: create(AgentRestrictionsSchema, {
    restricted: true,
    allowed: [AgentUse.PERSON],
  }),
});
const session = (id: string, agent: string, provider = "") =>
  create(SessionSchema, {
    id,
    title: id,
    agent,
    provider,
    model: "opus",
    state: SessionState.IDLE,
    activeMs: BigInt(now - 3_600_000),
  });

const exitBridge = create(ProviderSchema, {
  id: "b1",
  kind: ProviderKind.BRIDGE,
  exitId: "x1",
  engine: "claude",
});
const nodes: QuotaNode[] = [
  {
    key: "k1",
    node: "n1",
    name: "one",
    agents: [claude, codex, agy],
    providers: [exitBridge],
    limits: new Map(),
    sessions: [
      session("s1", "claude"),
      session("s2", "agy"),
      session("s3", "claude", "b1"),
      { ...session("w1", "claude"), parent: "vandra://n/nodes/n1/sessions/s1" },
      { ...session("a1", "claude"), unlisted: true },
    ],
  },
  {
    key: "k2",
    node: "n2",
    name: "two",
    agents: [claude, agy],
    providers: [],
    limits: new Map(),
    sessions: [],
  },
];
const exits: QuotaExit[] = [
  {
    id: "x1",
    name: "lent",
    engines: [create(EngineSchema, { agent: "claude", name: "Claude Code", own: true })],
    limits: new Map(),
  },
];
const tabs = quotaTabs(nodes, exits, now);
const source = (id: string) => tabs.flatMap((t) => t.sources).find((s) => s.id === id)!;
const chip = (id: string) =>
  tabs
    .flatMap((t) => t.sources)
    .flatMap((s) => s.sessions)
    .find((s) => s.id === id)!;
const from = (id: string) => source(chip(id).source);

describe("quotaTabs", () => {
  it("puts a bridged session under the Exit lending its agent", () => {
    expect(chip("s3").source).toBe("exit:x1:claude:");
    expect(tabs.map((t) => t.agent)).toEqual(["claude", "codex", "agy"]);
  });

  it("leaves out sessions another started and those archived", () => {
    expect(chip("w1")).toBeUndefined();
    expect(chip("a1")).toBeUndefined();
  });
});

describe("move", () => {
  it("bridges a session to an Exit, keeping its model, and back to its own sign-in", () => {
    expect(move(chip("s1"), from("s1"), source("exit:x1:claude:"), nodes)).toEqual({
      ok: true,
      bridge: { node: "exit:x1", engine: "claude", engineProvider: "" },
      model: "opus",
      effort: "",
    });
    expect(move(chip("s3"), from("s3"), source("own:n1:claude"), nodes)).toMatchObject({
      ok: true,
      provider: "",
    });
  });

  it("never moves an Antigravity session off its own sign-in", () => {
    expect(move(chip("s2"), from("s2"), source("exit:x1:claude:"), nodes, true)).toEqual({
      ok: false,
      reason: "fixed",
    });
    expect(targets(chip("s2"), from("s2"), tabs, nodes)).toEqual([]);
  });

  it("never lends Antigravity's sign-in to another session", () => {
    expect(move(chip("s1"), from("s1"), source("own:n2:agy"), nodes, true)).toEqual({
      ok: false,
      reason: "notLent",
    });
  });

  it("moves to another agent's source only when confirmed, without the model", () => {
    expect(move(chip("s1"), from("s1"), source("own:n1:codex"), nodes)).toEqual({
      ok: false,
      reason: "otherAgent",
    });
    expect(move(chip("s1"), from("s1"), source("own:n1:codex"), nodes, true)).toEqual({
      ok: true,
      bridge: { node: "n1", engine: "codex", engineProvider: "" },
      model: "",
      effort: "",
    });
    expect(confirms(from("s1"), source("own:n1:codex"))).toBe(true);
    expect(confirms(from("s1"), source("exit:x1:claude:"))).toBe(false);
    expect(targets(chip("s1"), from("s1"), tabs, nodes).map((s) => s.id)).toEqual([
      "own:n2:claude",
      "exit:x1:claude:",
      "own:n1:codex",
    ]);
  });
});
