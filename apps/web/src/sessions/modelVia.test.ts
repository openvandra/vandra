import { describe, expect, it } from "vitest";
import { agentFolds, bridges, type ViaAgent, viaLabel } from "./modelVia.ts";

const agent = (id: string, ...sources: string[]): ViaAgent => ({
  id,
  name: id,
  sources: sources.map((s) => ({ id: s, name: s })),
});

describe("agentFolds", () => {
  const machine = [
    agent("codex", "", "chatgpt"),
    agent("pi"),
    agent("claude", "provider-a", "provider-b"),
  ];
  const shown = (folds: ReturnType<typeof agentFolds>) =>
    folds.map((f) => `${f.agent.id}${f.open ? "+" : ""}`);

  it("puts the conversation's agent first and open, the others folded", () => {
    expect(shown(agentFolds(machine, "claude", "claude", new Set()))).toEqual(["claude+", "codex"]);
  });

  it("opens the agent the choice is on and those opened by hand", () => {
    const folds = agentFolds([...machine, agent("agy", "")], "claude", "codex", new Set(["agy"]));
    expect(shown(folds)).toEqual(["claude+", "codex+", "agy+"]);
  });

  it("opens the first where neither the conversation's agent nor the choice is", () => {
    expect(
      shown(agentFolds([agent("codex", ""), agent("agy", "")], "claude", "claude", new Set())),
    ).toEqual(["codex+", "agy"]);
  });
});

describe("viaLabel", () => {
  const runsOn = { node: "node-a", agent: "claude" };
  const base = {
    runsOn,
    machine: "node-b",
    source: "provider-a",
    agentName: "Codex",
    model: "Opus 5.5",
  };

  it("names only the provider and model by default", () => {
    const via = { ...runsOn, provider: "provider-a" };
    const label = viaLabel({ ...base, via });
    expect(label).toEqual({ text: "provider-a · Opus 5.5", full: "provider-a · Opus 5.5" });
    expect(bridges(runsOn, via)).toBe(false);
  });

  it("names an effort only when it is not the model's default", () => {
    const high = { id: "high", name: "High" };
    const via = { ...runsOn, provider: "provider-a" };
    expect(viaLabel({ ...base, via, effort: high, defaultEffort: "high" }).text).toBe(
      "provider-a · Opus 5.5",
    );
    expect(viaLabel({ ...base, via, effort: high, defaultEffort: "medium" }).text).toBe(
      "provider-a · Opus 5.5 · High",
    );
  });

  it("puts another machine first and names no effort for a bridge", () => {
    const via = { node: "node-b", agent: "claude", provider: "provider-a" };
    const label = viaLabel({ ...base, via, effort: { id: "high", name: "High" } });
    expect(label).toEqual({
      machine: "node-b",
      text: "provider-a · Opus 5.5",
      full: "node-b · provider-a · Opus 5.5",
    });
    expect(bridges(runsOn, via)).toBe(true);
  });

  it("marks another agent, naming its own sign-in by the agent", () => {
    const via = { node: "node-a", agent: "codex", provider: "" };
    expect(viaLabel({ ...base, via, model: "GPT-6" })).toEqual({
      agent: "codex",
      text: "Codex · GPT-6",
      full: "Codex · GPT-6",
    });
    expect(bridges(runsOn, via)).toBe(true);
  });

  it("names non-default effort on a bridge to another machine's own sign-in", () => {
    const via = { node: "node-b", agent: "claude", provider: "" };
    const high = { id: "high", name: "High" };
    expect(viaLabel({ ...base, via, effort: high, defaultEffort: "medium" })).toEqual({
      machine: "node-b",
      text: "Opus 5.5 · High",
      full: "node-b · Opus 5.5 · High",
    });
    expect(viaLabel({ ...base, via, effort: high, defaultEffort: "high" })).toEqual({
      machine: "node-b",
      text: "Opus 5.5",
      full: "node-b · Opus 5.5",
    });
  });

  it("names just the model for the conversation's agent's own sign-in", () => {
    expect(viaLabel({ ...base, via: { ...runsOn, provider: "" } }).text).toBe("Opus 5.5");
  });
});
