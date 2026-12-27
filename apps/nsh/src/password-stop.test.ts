import { Uncertain } from "@openvandra/keywire/state";
import { expect, test } from "nsh/test";
import { createBlackholeRemote } from "./client/blackhole-remote.ts";
import { NetworkSettingsClient } from "./client/network-settings.ts";

test("changing and turning off the password share a lock through cancellation and reconciliation", async () => {
  const settings = new NetworkSettingsClient();
  const bh = createBlackholeRemote();
  settings.attach(bh.remote, "node");
  settings.select("password");
  try {
    const clear = settings.password("").catch((e) => e);
    const change = settings.password("synthetic").catch((e) => e);
    expect(bh.pendingCount()).toBe(1);
    expect((await change) instanceof Error).toBe(true);
    settings.stopWaiting("password:clear");
    expect((await clear) instanceof Uncertain).toBe(true);
    expect(settings.snapshot.password).toBeUndefined();
    settings.select("joining");
    await expect(settings.joiningPassword("synthetic")).rejects.toThrow("unknown");
    expect(bh.calls.length).toBe(1);
    expect(bh.outcomeQueries).toEqual([bh.calls[0]!.id]);
    bh.setOutcome(bh.calls[0]!.id!, {
      state: "rejected",
      epoch: new Uint8Array([1]),
      digest: new Uint8Array([2]),
      code: "denied",
      message: "Refused",
    });
    await expect(settings.joiningPassword("synthetic")).rejects.toThrow("Refused");
    expect(bh.calls.length).toBe(1);
    const next = settings.joiningPassword("synthetic").catch((e) => e);
    expect(bh.calls.length).toBe(2);
    settings.stopWaiting("password:save");
    await next;
  } finally {
    settings.attach(undefined);
  }
});

test("the joining page can stop a password write independently of a method change", async () => {
  const settings = new NetworkSettingsClient();
  const bh = createBlackholeRemote();
  settings.attach(bh.remote, "node");
  settings.select("joining");
  try {
    const method = settings
      .configureJoining("provider", false, new Uint8Array(), {})
      .catch((e) => e);
    const password = settings.joiningPassword("synthetic").catch((e) => e);
    expect(bh.pendingCount()).toBe(2);
    settings.stopWaiting("password:save");
    expect((await password) instanceof Uncertain).toBe(true);
    expect(settings.snapshot.pendingActions.has("joining:provider")).toBe(true);
    settings.stopWaiting("joining:provider");
    expect((await method) instanceof Uncertain).toBe(true);
    expect(bh.pendingCount()).toBe(0);
    expect(bh.calls.length).toBe(2);
  } finally {
    for (const key of settings.snapshot.pendingActions) settings.stopWaiting(key);
    settings.attach(undefined);
  }
});
