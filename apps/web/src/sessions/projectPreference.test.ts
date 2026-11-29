import { afterEach, expect, it, vi } from "vitest";
import { readProjectPick, rememberedProject, rememberProject } from "./projectPreference.ts";
import type { ProjectRow } from "./projectsList.ts";

afterEach(() => vi.unstubAllGlobals());

it("stores a timestamped last pick separately for each Node", () => {
  const stored = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => stored.get(key) ?? null,
    setItem: (key: string, value: string) => stored.set(key, value),
  });
  rememberProject("node-a", "/work/orchard");
  rememberProject("node-b", "/work/garden");
  expect(readProjectPick("node-a")).toEqual({ path: "/work/orchard", ms: expect.any(Number) });
  expect(readProjectPick("node-b")).toEqual({ path: "/work/garden", ms: expect.any(Number) });
  expect(readProjectPick("node-c")).toBeUndefined();
});

it.each(["invalid", "[]", '{"path":42,"ms":1}', '{"path":"/work/orchard","ms":-1}'])(
  "ignores malformed browser preferences: %s",
  (value) => {
    vi.stubGlobal("localStorage", { getItem: () => value });
    expect(readProjectPick("node-a")).toBeUndefined();
  },
);

it("still permits picking a project when storage is unavailable", () => {
  vi.stubGlobal("localStorage", {
    getItem: () => {
      throw new Error("Unavailable");
    },
    setItem: () => {
      throw new Error("Unavailable");
    },
  });
  expect(() => rememberProject("node-a", "/work/orchard")).not.toThrow();
  expect(readProjectPick("node-a")).toBeUndefined();
});

it("starts in the project last chosen while it is still there, and in none once none is chosen", () => {
  const stored = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => stored.get(key) ?? null,
    setItem: (key: string, value: string) => stored.set(key, value),
  });
  const row = (node: string, path: string, unavailable?: string) =>
    ({ node: { key: node }, path, ...(unavailable ? { unavailable } : {}) }) as ProjectRow;
  const rows = [row("node-a", "/work/orchard"), row("node-a", "/work/gone", "Not found")];
  expect(rememberedProject(rows, "node-a")).toBeNull();
  rememberProject("node-a", "/work/orchard");
  expect(rememberedProject(rows, "node-a")).toBe("/work/orchard");
  expect(rememberedProject(rows, "node-b")).toBeNull();
  rememberProject("node-a", "/work/gone");
  expect(rememberedProject(rows, "node-a")).toBeNull();
  rememberProject("node-a", "/work/orchard");
  rememberProject("node-a", "");
  expect(rememberedProject(rows, "node-a")).toBeNull();
});
