import { afterEach, expect, it, vi } from "vitest";
import { readDraftPick, rememberDraftPick } from "./draftPick.ts";

afterEach(() => vi.unstubAllGlobals());

function stubStorage() {
  const stored = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => stored.get(key) ?? null,
    setItem: (key: string, value: string) => stored.set(key, value),
  });
  return stored;
}

it("keeps a draft's pick for each Node, with when it was made", () => {
  stubStorage();
  const before = Date.now();
  rememberDraftPick("node-a", { agent: "pi", provider: "relay", model: "typed-model" });
  const read = readDraftPick("node-a");
  expect(read.pick).toEqual({ agent: "pi", provider: "relay", model: "typed-model" });
  expect(read.ms).toBeGreaterThanOrEqual(before);
  expect(readDraftPick("node-b")).toEqual({ pick: {}, ms: 0 });
});

it.each(["invalid", "[]", '{"agent":"pi"}', '{"agent":42,"ms":1}'])(
  "ignores a malformed pick: %s",
  (value) => {
    vi.stubGlobal("localStorage", { getItem: () => value });
    expect(readDraftPick("node-a").pick).toEqual({});
  },
);
