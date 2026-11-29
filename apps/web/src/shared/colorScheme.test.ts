import { describe, expect, it } from "vitest";
import { followColorScheme, nextScheme } from "./colorScheme.ts";

function fakeQuery(matches: boolean) {
  const listeners = new Set<() => void>();
  return {
    matches,
    addEventListener: (_: string, l: () => void) => listeners.add(l),
    removeEventListener: (_: string, l: () => void) => listeners.delete(l),
    set(value: boolean) {
      this.matches = value;
      for (const l of listeners) l();
    },
    listeners,
  };
}

function fakeRoot() {
  const classes = new Set<string>();
  return {
    classes,
    classList: {
      toggle: (name: string, force?: boolean) => {
        if (force) classes.add(name);
        else classes.delete(name);
        return classes.has(name);
      },
    },
  };
}

describe("followColorScheme", () => {
  it("applies the current setting and follows changes", () => {
    const query = fakeQuery(true);
    const root = fakeRoot();
    followColorScheme(query, root);
    expect(root.classes.has("dark")).toBe(true);
    query.set(false);
    expect(root.classes.has("dark")).toBe(false);
    query.set(true);
    expect(root.classes.has("dark")).toBe(true);
  });

  it("tells of each change once applied", () => {
    const query = fakeQuery(false);
    const root = fakeRoot();
    const seen: boolean[] = [];
    followColorScheme(query, root, () => seen.push(root.classes.has("dark")));
    query.set(true);
    expect(seen).toEqual([false, true]);
  });

  it("stops following once disposed", () => {
    const query = fakeQuery(false);
    const root = fakeRoot();
    followColorScheme(query, root).dispose();
    expect(query.listeners.size).toBe(0);
    query.set(true);
    expect(root.classes.has("dark")).toBe(false);
  });

  it("keeps a chosen scheme over the system's, in this browser, until system is chosen", () => {
    const query = fakeQuery(false);
    const root = fakeRoot();
    const saved = new Map<string, string>();
    const store = {
      getItem: (k: string) => saved.get(k) ?? null,
      setItem: (k: string, v: string) => void saved.set(k, v),
    };
    const scheme = followColorScheme(query, root, undefined, store);
    scheme.set("dark");
    query.set(false);
    expect(root.classes.has("dark")).toBe(true);
    const again = followColorScheme(fakeQuery(false), fakeRoot(), undefined, store);
    expect(again.scheme).toBe("dark");
    scheme.set("system");
    expect(root.classes.has("dark")).toBe(false);
    query.set(true);
    expect(root.classes.has("dark")).toBe(true);
    saved.set("vandra.colorScheme", "neon");
    expect(followColorScheme(query, fakeRoot(), undefined, store).scheme).toBe("system");
    expect([nextScheme("system"), nextScheme("light"), nextScheme("dark")]).toEqual([
      "light",
      "dark",
      "system",
    ]);
  });
});
