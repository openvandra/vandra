import { expect, it } from "vitest";
import { importRecovery, isImportFailure } from "./importRecovery.ts";

it("reloads once across concurrent failures and replacement documents, then permits a later recovery", () => {
  const values = new Map<string, string>();
  const storage = {
    getItem: (key: string) => values.get(key) ?? null,
    setItem: (key: string, value: string) => void values.set(key, value),
  };
  let time = 100_000;
  let reloads = 0;
  const make = () =>
    importRecovery(
      storage,
      () => reloads++,
      () => time,
    );
  const recover = make();
  expect(recover()).toBe(true);
  expect(recover()).toBe(true);
  expect(reloads).toBe(1);
  expect(make()()).toBe(false);
  time += 60_001;
  expect(make()()).toBe(true);
  expect(reloads).toBe(2);
});

it("does not navigate when storage is unavailable", () => {
  const recover = importRecovery(
    {
      getItem: () => {
        throw new Error("disabled");
      },
      setItem: () => {},
    },
    () => {
      throw new Error("must not reload");
    },
  );
  expect(recover()).toBe(false);
});

it("recognizes browser import errors without treating application errors as imports", () => {
  for (const message of [
    "Importing a module script failed.",
    "Failed to fetch dynamically imported module: https://example.test/chunk.js",
    "error loading dynamically imported module",
  ])
    expect(isImportFailure(new TypeError(message))).toBe(true);
  expect(isImportFailure(new Error("Failed to fetch"))).toBe(false);
  expect(isImportFailure(new Error("Invalid session"))).toBe(false);
});
