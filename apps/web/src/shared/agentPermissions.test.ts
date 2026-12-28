import { expect, it } from "vitest";
import { createAgentPermissions } from "./agentPermissions.ts";

it("persists per-agent default permissions and clears back to follow-last", () => {
  const map = new Map<string, string>();
  const store = {
    getItem: (k: string) => map.get(k) ?? null,
    setItem: (k: string, v: string) => void map.set(k, v),
  };
  const pref = createAgentPermissions(store);
  expect(pref.get("claude")).toBe("");
  expect(pref.all).toEqual({});

  let calls = 0;
  const off = pref.subscribe(() => calls++);
  pref.set("claude", "dangerous");
  pref.set("agy-acp", "dangerous");
  expect(pref.get("claude")).toBe("dangerous");
  expect(pref.all).toEqual({ claude: "dangerous", "agy-acp": "dangerous" });
  expect(calls).toBe(2);

  // Reloading from the same store keeps both entries.
  const reloaded = createAgentPermissions(store);
  expect(reloaded.all).toEqual({ claude: "dangerous", "agy-acp": "dangerous" });

  // Clearing an agent removes it so it follows the last conversation again.
  pref.set("claude", "");
  expect(pref.get("claude")).toBe("");
  expect(createAgentPermissions(store).all).toEqual({ "agy-acp": "dangerous" });

  off();
  pref.set("agy-acp", "");
  expect(calls).toBe(3);
});

it("ignores corrupt JSON and survives throwing storage", () => {
  expect(
    createAgentPermissions({
      getItem: () => "{broken",
      setItem: () => {},
    }).all,
  ).toEqual({});

  const throwing = createAgentPermissions({
    getItem: () => {
      throw new Error("denied");
    },
    setItem: () => {
      throw new Error("denied");
    },
  });
  expect(throwing.all).toEqual({});
  throwing.set("claude", "dangerous");
  expect(throwing.get("claude")).toBe("dangerous");
});

it("merges writes against latest storage and syncs across tabs via storage events", () => {
  const map = new Map<string, string>();
  const store = {
    getItem: (k: string) => map.get(k) ?? null,
    setItem: (k: string, v: string) => void map.set(k, v),
  };
  const listeners = new Set<(e: { key: string | null; newValue?: string | null }) => void>();
  const events = {
    addEventListener: (
      _: "storage",
      fn: (e: { key: string | null; newValue?: string | null }) => void,
    ) => void listeners.add(fn),
    removeEventListener: (
      _: "storage",
      fn: (e: { key: string | null; newValue?: string | null }) => void,
    ) => void listeners.delete(fn),
  };

  // Start with Dangerous pinned for Claude in both tabs.
  createAgentPermissions(store).set("claude", "dangerous");
  const tabA = createAgentPermissions(store, events);
  const tabB = createAgentPermissions(store, events);
  expect(tabA.get("claude")).toBe("dangerous");
  expect(tabB.get("claude")).toBe("dangerous");

  // Clear Claude in tab A, then edit Codex in tab B before any storage event:
  // tab B must merge against latest storage and never restore Dangerous for Claude.
  tabA.set("claude", "");
  tabB.set("codex", "auto");
  expect(tabB.all).toEqual({ codex: "auto" });
  expect(createAgentPermissions(store).all).toEqual({ codex: "auto" });

  // Subscribed tab synchronizes immediately when a storage event arrives.
  let notified = 0;
  const off = tabA.subscribe(() => notified++);
  tabB.set("codex", "");
  for (const fn of listeners) {
    fn({
      key: "vandra.agentDefaultPermissions",
      newValue: map.get("vandra.agentDefaultPermissions") ?? null,
    });
  }
  expect(tabA.all).toEqual({});
  expect(notified).toBe(1);
  off();
  expect(listeners.size).toBe(0);
});

it("ignores stale delayed storage events that arrive after a newer local write", () => {
  const map = new Map<string, string>();
  const store = {
    getItem: (k: string) => map.get(k) ?? null,
    setItem: (k: string, v: string) => void map.set(k, v),
  };
  const listeners = new Set<(e: { key: string | null; newValue?: string | null }) => void>();
  const events = {
    addEventListener: (
      _: "storage",
      fn: (e: { key: string | null; newValue?: string | null }) => void,
    ) => void listeners.add(fn),
    removeEventListener: (
      _: "storage",
      fn: (e: { key: string | null; newValue?: string | null }) => void,
    ) => void listeners.delete(fn),
  };

  createAgentPermissions(store).set("claude", "dangerous");
  const tabA = createAgentPermissions(store, events);
  const tabB = createAgentPermissions(store, events);
  const offB = tabB.subscribe(() => {});

  // Tab A writes Codex; its storage event is queued before Tab B clears Claude.
  tabA.set("codex", "auto");
  const staleEventValue = map.get("vandra.agentDefaultPermissions") ?? null;
  expect(staleEventValue).toContain("dangerous");

  // Tab B clears Claude before A's event is delivered.
  tabB.set("claude", "");
  expect(tabB.all).toEqual({ codex: "auto" });

  // Delivering A's delayed event must read live storage and must not restore Claude Dangerous.
  for (const fn of listeners) {
    fn({ key: "vandra.agentDefaultPermissions", newValue: staleEventValue });
  }
  expect(tabB.all).toEqual({ codex: "auto" });
  expect(tabB.get("claude")).toBe("");
  offB();
});

it("preserves unsaved local clears and edits when getItem works but setItem throws", () => {
  const map = new Map<string, string>([
    ["vandra.agentDefaultPermissions", JSON.stringify({ claude: "dangerous" })],
  ]);
  let allowWrite = false;
  const store = {
    getItem: (k: string) => map.get(k) ?? null,
    setItem: (k: string, v: string) => {
      if (!allowWrite) throw new Error("quota exceeded");
      map.set(k, v);
    },
  };

  const pref = createAgentPermissions(store);
  expect(pref.get("claude")).toBe("dangerous");

  // Clear Claude while setItem throws; subsequent edits and subscribe must keep it cleared
  // and surface the save failure until storage becomes writable again.
  expect(pref.saveError).toBe(false);
  expect(pref.set("claude", "")).toBe(false);
  expect(pref.saveError).toBe(true);
  expect(pref.all).toEqual({});
  expect(pref.set("codex", "auto")).toBe(false);
  expect(pref.saveError).toBe(true);
  expect(pref.all).toEqual({ codex: "auto" });

  const off = pref.subscribe(() => {});
  expect(pref.all).toEqual({ codex: "auto" });
  expect(pref.get("claude")).toBe("");

  // Once writes succeed again, the combined state is persisted, unsaved overrides flush,
  // and saveError clears.
  allowWrite = true;
  expect(pref.set("pi", "full")).toBe(true);
  expect(pref.saveError).toBe(false);
  expect(pref.all).toEqual({ codex: "auto", pi: "full" });
  expect(createAgentPermissions(store).all).toEqual({ codex: "auto", pi: "full" });
  off();
});
