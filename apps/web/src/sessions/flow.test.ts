import { afterEach, expect, it, vi } from "vitest";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.resetModules();
});

it("reuses prompts and checkpoints across reloads and isolates a forgotten device", async () => {
  const data = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => data.get(key) ?? null,
    setItem: (key: string, value: string) => data.set(key, value),
    removeItem: (key: string) => data.delete(key),
  });
  const steps = { prompts: ["plan", "implement", "review"], pauseBefore: [2] };
  const page = await import("./flow.ts");
  expect(page.saveFlow(steps)).toBe(true);
  vi.resetModules();
  const next = await import("./flow.ts");
  expect(next.loadFlow()).toEqual(steps);
  expect(next.saveFlow({ prompts: ["plan", " "], pauseBefore: [] })).toBe(false);
  for (const pauseBefore of [[1], [2, 2], [4], [2.5]]) {
    expect(next.saveFlow({ ...steps, pauseBefore })).toBe(false);
  }
  expect(next.loadFlow()).toEqual(steps);
  const { forgetStoredDrafts } = await import("./draftStorage.ts");
  forgetStoredDrafts();
  expect(next.loadFlow()).toBeNull();
  expect(page.saveFlow(steps)).toBe(false);
});

it("bounds both individual prompts and the batch in UTF-8 bytes", async () => {
  const { validFlow } = await import("./flow.ts");
  const large = "é".repeat(32768);
  expect(validFlow([large, large, large, large])).toBe(true);
  expect(validFlow([large, large, large, large, "x"])).toBe(false);
  expect(validFlow([`${large}x`, "next"])).toBe(false);
  expect(validFlow(Array(17).fill("step"))).toBe(false);
  expect(validFlow(["step", 1])).toBe(false);
});
