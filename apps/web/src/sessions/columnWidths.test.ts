import { afterEach, expect, it, vi } from "vitest";
import { readColumnWidths, rememberColumnWidths } from "./columnWidths.ts";

const store = new Map<string, string>();
vi.stubGlobal("localStorage", {
  getItem: (k: string) => store.get(k) ?? null,
  setItem: (k: string, v: string) => store.set(k, v),
});
afterEach(() => store.clear());

it("keeps the widths a user dragged the folder columns to", () => {
  rememberColumnWidths({ 0: 240, 2: 320 });
  expect(readColumnWidths()).toEqual({ 0: 240, 2: 320 });
});

it("ignores stored widths it cannot use", () => {
  store.set("vandra.folderColumns", JSON.stringify({ 0: -5, x: 200, 1: "wide", 2: 300 }));
  expect(readColumnWidths()).toEqual({ 2: 300 });
  store.set("vandra.folderColumns", "not json");
  expect(readColumnWidths()).toEqual({});
});
