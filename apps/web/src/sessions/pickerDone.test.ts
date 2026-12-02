import { describe, expect, it } from "vitest";
import { settle } from "./pickerDone.ts";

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
