import { sessionUri } from "@vandra/app";
import { afterEach, expect, it, vi } from "vitest";
import { readSidebarFolds, saveSidebarFolds } from "./sidebarFolds.ts";

afterEach(() => vi.unstubAllGlobals());

it("remembers explicit opens and closes per Network without storing unrelated folds", () => {
  let value: string | null = null;
  vi.stubGlobal("localStorage", {
    getItem: () => value,
    setItem: (_key: string, next: string) => {
      value = next;
    },
  });
  expect(readSidebarFolds()).toEqual({});
  const fold = (n: number) =>
    `${sessionUri(new Uint8Array(32).fill(n), "0b".repeat(16), "a".repeat(26))}:folded`;
  const choices = { [fold(1)]: true, [fold(2)]: false };
  saveSidebarFolds({ ...choices, "a:project": true, "unknown:folded": true });
  expect(readSidebarFolds()).toEqual(choices);
});

it("ignores corrupt preferences and tolerates blocked storage", () => {
  vi.stubGlobal("localStorage", { getItem: () => "{" });
  expect(readSidebarFolds()).toEqual({});
  vi.stubGlobal("localStorage", undefined);
  expect(() => saveSidebarFolds({ "a:p:folded": true })).not.toThrow();
  expect(readSidebarFolds()).toEqual({});
});
