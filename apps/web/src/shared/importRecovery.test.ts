import { expect, it, vi } from "vitest";
import { importRecovery, isImportFailure, reloadReachablePage } from "./importRecovery.ts";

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
      async () => {
        reloads++;
        return true;
      },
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

it("reloads a reachable origin without using a cached page or sending the route fragment", async () => {
  const request = vi.fn<typeof fetch>().mockResolvedValue(new Response(null));
  const reload = vi.fn();
  expect(await reloadReachablePage("https://page.example/#/c/synthetic", reload, request)).toBe(
    true,
  );
  expect(request).toHaveBeenCalledWith("https://page.example/", {
    method: "HEAD",
    cache: "no-store",
    signal: expect.any(AbortSignal),
  });
  expect(reload).toHaveBeenCalledOnce();
});

it("keeps the current document when its origin is unreachable or serves an error", async () => {
  const reload = vi.fn();
  const offline = vi.fn<typeof fetch>().mockRejectedValue(new TypeError("Failed to fetch"));
  const unavailable = vi.fn<typeof fetch>().mockResolvedValue(new Response(null, { status: 503 }));
  expect(await reloadReachablePage("https://page.example/", reload, offline)).toBe(false);
  expect(await reloadReachablePage("https://page.example/", reload, unavailable)).toBe(false);
  expect(reload).not.toHaveBeenCalled();
});

it("coalesces a pending origin probe and permits a later attempt after an offline failure", async () => {
  const values = new Map<string, string>();
  let time = 100_000;
  const probe = Promise.withResolvers<boolean>();
  const reload = vi.fn().mockReturnValue(probe.promise);
  const recover = importRecovery(
    {
      getItem: (key) => values.get(key) ?? null,
      setItem: (key, value) => void values.set(key, value),
    },
    reload,
    () => time,
  );
  expect(recover()).toBe(true);
  expect(recover()).toBe(true);
  expect(reload).toHaveBeenCalledOnce();
  probe.resolve(false);
  await probe.promise;
  expect(recover()).toBe(false);
  time += 60_001;
  expect(recover()).toBe(true);
  expect(reload).toHaveBeenCalledTimes(2);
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
