import { describe, expect, it } from "vitest";
import { effortOnly, settle, touchSessionBase } from "./pickerDone.ts";

describe("what a touch page's Done says", () => {
  const now = { agent: "a", choice: { provider: "p", model: "big", effort: "low" } };
  const fresh = { provider: "", model: "", effort: "" };
  // Every model here thinks "high", none "max".
  const keep = (_: unknown, effort: string) => (effort === "max" ? "" : effort);

  it("is another agent with the thinking told, in either order", () => {
    const want = { said: { agent: "b", choice: { ...fresh, effort: "high" } } };
    expect(settle(now, { agent: "b", effort: "high" }, fresh, keep)).toEqual(want);
    expect(settle(now, { effort: "high", agent: "b" }, fresh, keep)).toEqual(want);
  });

  it("is the model picked with the thinking told, as the model has it", () => {
    const pick = { agent: "b", choice: { provider: "", model: "m", effort: "" } };
    expect(settle(now, { agent: "b", pick, effort: "high" }, fresh, keep)).toEqual({
      said: { agent: "b", choice: { provider: "", model: "m", effort: "high" } },
    });
    expect(settle(now, { pick, effort: "max" }, fresh, keep)).toEqual({ said: pick });
  });

  it("is another agent alone, or the thinking on the current model", () => {
    expect(settle(now, { agent: "b" }, fresh, keep)).toEqual({ agent: "b" });
    expect(settle(now, { effort: "high" }, fresh, keep)).toEqual({
      said: { ...now, choice: { ...now.choice, effort: "high" } },
    });
    expect(settle(now, {}, fresh, keep)).toBeUndefined();
  });
});

describe("session effort changes", () => {
  it("leaves the model to the Node for a slider change, including a reset", () => {
    const latest = { provider: "new", model: "big", effort: "low" };
    expect({ ...latest, ...effortOnly({ effort: "high" }) }).toEqual({ ...latest, effort: "high" });
    expect({ ...latest, ...effortOnly({ effort: "" }) }).toEqual({ ...latest, effort: "" });
  });

  it("keeps a touch page's model and effort together", () => {
    const pick = { agent: "a", choice: { provider: "p", model: "new", effort: "" } };
    expect(effortOnly({ pick, effort: "high" })).toBeUndefined();
    expect(effortOnly({ agent: "b", effort: "high" })).toBeUndefined();
  });
});

describe("a session update while editing on touch", () => {
  const old = { agent: "a", choice: { provider: "", model: "neon", effort: "low" } };
  const next = { agent: "a", choice: { provider: "p", model: "pro", effort: "fast" } };

  it("compares Done with the original route and effort until the sheet closes", () => {
    const opened = touchSessionBase(undefined, old);
    const synced = touchSessionBase(opened, next);
    expect(synced?.choice).toEqual(old.choice);
    const closed = touchSessionBase(synced, undefined);
    expect(touchSessionBase(closed, next)?.choice).toEqual(next.choice);
  });

  it("does not carry a draft into a different agent", () => {
    const other = { ...next, agent: "b" };
    expect(touchSessionBase(old, other)?.choice).toEqual(other.choice);
  });
});
