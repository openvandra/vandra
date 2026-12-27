import { Uncertain } from "@openvandra/keywire/state";
import { expect, test } from "nsh/test";
import { createBlackholeRemote, installFakeClock } from "./client/blackhole-remote.ts";
import { NativeBrowser } from "./client/browser.ts";
import { ExitClient } from "./client/exits.ts";
import { NetworkSettingsClient } from "./client/network-settings.ts";
import { SharingClient } from "./client/sharing.ts";

test("stopping an installation leaves the other settings request alone", async () => {
  const settings = new NetworkSettingsClient();
  const bh = createBlackholeRemote();
  settings.attach(bh.remote, "node");
  try {
    const install = settings.installUpdate(false).catch((e) => e);
    const rename = settings.rename("new").catch((e) => e);
    settings.stopWaiting?.("update:install");
    expect(bh.pendingCount()).toBe(1);
    expect((await install) instanceof Uncertain).toBe(true);
    expect(settings.snapshot.pendingActions.has("rename")).toBe(true);
    expect(settings.snapshot.update).toBeUndefined();
    settings.stopWaiting("rename");
    await rename;
    expect(bh.pendingCount()).toBe(0);
  } finally {
    settings.attach(undefined);
  }
});

test("stopping one revocation keeps the other grant pending", async () => {
  const exits = new ExitClient();
  const bh = createBlackholeRemote();
  exits.attach(bh.remote, "node");
  try {
    const a = exits.revoke(new Uint8Array([1])).catch((e) => e);
    const b = exits.revoke(new Uint8Array([2])).catch((e) => e);
    exits.stopWaiting?.("lending:revoke:01");
    expect(bh.pendingCount()).toBe(1);
    await a;
    expect(exits.snapshot.error).toContain("did not confirm");
    expect(exits.snapshot.pendingActions.has("lending:revoke:02")).toBe(true);
    exits.stopWaiting("lending:revoke:02");
    await b;
    expect(bh.pendingCount()).toBe(0);
  } finally {
    exits.attach(undefined);
  }
});

test("sharing cancellation is scoped to one row and cannot report success", async () => {
  const sharing = new SharingClient();
  const bh = createBlackholeRemote();
  sharing.attach(bh.remote, "node");
  try {
    const a = sharing.revoke(new Uint8Array([1])).catch((e) => e);
    const b = sharing.remove(new Uint8Array([2])).catch((e) => e);
    sharing.stopWaiting?.("revoke:01");
    expect(bh.pendingCount()).toBe(1);
    expect((await a) instanceof Uncertain).toBe(true);
    expect(sharing.snapshot.pendingActions?.has("remove:02")).toBe(true);
    sharing.stopWaiting("remove:02");
    await b;
    expect(bh.pendingCount()).toBe(0);
  } finally {
    sharing.attach(undefined);
  }
});

test("a browser download deadline unlocks the status check without repeating the write", async () => {
  const clock = installFakeClock();
  const browser = new NativeBrowser();
  const bh = createBlackholeRemote();
  browser.attach(bh.remote);
  try {
    const pending = browser.installation(true);
    await clock.advance(15_000);
    expect(browser.snapshot.installing).toBe(true);
    await clock.advance(300_000);
    expect(browser.snapshot.installing).toBe(false);
    await pending;
    expect(browser.snapshot.installUnknown).toBe(true);
    expect(bh.pendingCount()).toBe(0);
    await browser.installation(true);
    expect(bh.calls.length).toBe(1);
  } finally {
    browser.attach(undefined);
    clock.restore();
  }
});
