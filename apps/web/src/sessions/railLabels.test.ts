import { afterEach, expect, it, vi } from "vitest";
import { readRailLabels, rememberRailLabels } from "./railLabels.ts";

afterEach(() => vi.unstubAllGlobals());

it("defaults to icons and remembers both rail choices", () => {
  const store = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => store.get(key) ?? null,
    setItem: (key: string, value: string) => store.set(key, value),
  });
  expect(readRailLabels()).toBe(false);
  rememberRailLabels(true);
  expect(readRailLabels()).toBe(true);
  rememberRailLabels(false);
  expect(readRailLabels()).toBe(false);
});

it("keeps navigation usable when storage is denied", () => {
  const denied = () => {
    throw new Error("storage denied");
  };
  vi.stubGlobal("localStorage", { getItem: denied, setItem: denied });
  expect(readRailLabels()).toBe(false);
  expect(() => rememberRailLabels(true)).not.toThrow();
});
