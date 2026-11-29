import { describe, expect, it } from "vitest";
import { enterKey } from "./enterKey.ts";

function memory() {
  const m = new Map<string, string>();
  return {
    getItem: (k: string) => m.get(k) ?? null,
    setItem: (k: string, v: string) => void m.set(k, v),
  };
}

describe("enterKey", () => {
  it("sends until a browser chooses new lines, and keeps that choice", () => {
    const store = memory();
    const first = enterKey(store);
    expect(first.sends).toBe(true);
    first.set(false);
    expect(enterKey(store).sends).toBe(false);
  });
});
