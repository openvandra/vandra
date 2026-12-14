import { afterEach, expect, it, vi } from "vitest";
import { readSidebarFolds, saveSidebarFolds } from "./sidebarFolds.ts";

afterEach(() => vi.unstubAllGlobals());

it("remembers explicit opens and closes per Node without storing unrelated folds", () => {
  let value: string | null = null;
  vi.stubGlobal("localStorage", {
    getItem: () => value,
    setItem: (_key: string, next: string) => {
      value = next;
    },
  });
  expect(readSidebarFolds()).toEqual({});
  saveSidebarFolds({ "a:p:folded": true, "b:p:folded": false, "a:project": true });
  expect(readSidebarFolds()).toEqual({ "a:p:folded": true, "b:p:folded": false });
});

it("ignores corrupt preferences and tolerates blocked storage", () => {
  vi.stubGlobal("localStorage", { getItem: () => "{" });
  expect(readSidebarFolds()).toEqual({});
  vi.stubGlobal("localStorage", undefined);
  expect(() => saveSidebarFolds({ "a:p:folded": true })).not.toThrow();
  expect(readSidebarFolds()).toEqual({});
});
