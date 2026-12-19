import { expect, it } from "vitest";
import { createLocalPathClick } from "./localPathClick.ts";

it("defaults to preview and persists changes", () => {
  const map = new Map<string, string>();
  const store = {
    getItem: (k: string) => map.get(k) ?? null,
    setItem: (k: string, v: string) => void map.set(k, v),
  };
  const pref = createLocalPathClick(store);
  expect(pref.action).toBe("preview");

  let calls = 0;
  const off = pref.subscribe(() => calls++);
  pref.set("finder");
  expect(pref.action).toBe("finder");
  expect(calls).toBe(1);
  expect(createLocalPathClick(store).action).toBe("finder");

  off();
  pref.set("preview");
  expect(calls).toBe(1);
});

it("falls back to preview on unknown stored values", () => {
  const pref = createLocalPathClick({
    getItem: () => "unknown",
    setItem: () => {},
  });
  expect(pref.action).toBe("preview");
});

it("falls back to preview when storage throws", () => {
  const pref = createLocalPathClick({
    getItem: () => {
      throw new Error("storage disabled");
    },
    setItem: () => {
      throw new Error("storage disabled");
    },
  });
  expect(pref.action).toBe("preview");
  pref.set("finder");
  expect(pref.action).toBe("finder");
});
