import { create, toBinary } from "@bufbuild/protobuf";
import { Uncertain } from "@openvandra/keywire/state";
import {
  API,
  BrowserTabSchema,
  DirectoriesSchema,
  declared,
  UpdateSchema,
  UpdateState,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { createBlackholeRemote, installFakeClock } from "./blackhole-remote.ts";
import { NativeBrowser } from "./browser.ts";
import { DeviceCommands } from "./device-commands.ts";
import { ExitClient } from "./exits.ts";
import { FolderBrowser } from "./folder-browser.ts";
import { NetworkSettingsClient } from "./network-settings.ts";
import { ProjectClient } from "./projects.ts";

// Runs identically on baseline 34 (expected RED) and patched tree (expected GREEN).
const COMMAND_TIMEOUT = 15_000;
const READ_TIMEOUT = 12_000;

test("different actions on the same resource do not block each other", async () => {
  const commands = new DeviceCommands(() => {});
  let finish!: () => void;
  const rename = commands.run(
    "node-1",
    "dev-1",
    "rename",
    () =>
      new Promise((resolve) => {
        finish = () => resolve({ accepted: true });
      }),
  );
  // Revoke on the same device must not be blocked by pending rename.
  await commands.run("node-1", "dev-1", "revoke", async () => ({ accepted: true }));
  // Keep on the same device must not be blocked either.
  await commands.run("node-1", "dev-1", "keep", async () => ({ accepted: true }));
  finish();
  await rename;
});

test("settled commands auto-evict past 500 without failing while unsettled entries stay protected", async () => {
  const commands = new DeviceCommands(() => {});
  await expect(
    commands.run("node-1", "keep-uncertain", "revoke", async () => {
      throw new Uncertain(new Uint8Array(16).fill(9), "lost");
    }),
  ).rejects.toThrow();

  for (let i = 0; i < 550; i++) {
    await commands.run("node-1", `device-${i}`, "rename", async () => ({ accepted: true }));
  }

  expect(commands.snapshot("node-1").get("keep-uncertain")?.phase).toBe("uncertain");
});

test("blackhole write command times out to Uncertain under fake clock instead of hanging forever", async () => {
  const clock = installFakeClock();
  try {
    const bh = createBlackholeRemote({ mode: "blackhole" });
    const commands = new DeviceCommands(() => {});
    let settled = false;
    let caught: unknown;
    const work = commands
      .run("node-1", "dev-1", "rename", () =>
        bh.remote.command(declared(API.deviceRename).name, new Uint8Array()),
      )
      .then(
        () => {
          settled = true;
        },
        (err) => {
          settled = true;
          caught = err;
        },
      );

    await clock.advance(COMMAND_TIMEOUT + 1000);
    await Promise.race([work, Promise.resolve()]);
    expect(settled).toBe(true);
    expect(caught instanceof Uncertain).toBe(true);
    expect(commands.snapshot("node-1").get("dev-1")?.phase).toBe("uncertain");
  } finally {
    clock.restore();
  }
});

test("blackhole FolderBrowser read times out and unlocks loading state under fake clock", async () => {
  const clock = installFakeClock();
  try {
    const bh = createBlackholeRemote({ mode: "blackhole" });
    const folders = new FolderBrowser(
      (path) =>
        bh.remote
          .query(declared(API.fileList).name, new Uint8Array())
          .then(() => create(DirectoriesSchema, { path, home: "/work/sample", dirs: [] })),
      () => {},
      { notFound: "Not found", invalid: "Invalid", failed: "Failed: {error}", limit: "Limit" },
    );
    const open = folders.open("");
    expect(folders.state.loading).toBe(true);
    await clock.advance(READ_TIMEOUT + 1000);
    await Promise.race([open, Promise.resolve()]);
    expect(folders.state.loading).toBe(false);
    expect(folders.state.error.length > 0).toBe(true);
  } finally {
    clock.restore();
  }
});

test("blackhole NetworkSettingsClient unlocks rename on timeout without cutting off slow installUpdate", async () => {
  const clock = installFakeClock();
  try {
    const bh = createBlackholeRemote({ mode: "blackhole" });
    const settings = new NetworkSettingsClient();
    settings.attach(bh.remote, "node-1");

    let renameErr: unknown;
    let renameDone = false;
    const rename = settings.rename("Updated").catch((err) => {
      renameErr = err;
      renameDone = true;
    });
    // Independent action (installUpdate) is not blocked by rename and is slow (no short timeout).
    let installDone = false;
    const install = settings.installUpdate(false).then(
      () => {
        installDone = true;
      },
      () => {
        installDone = true;
      },
    );

    await clock.advance(COMMAND_TIMEOUT + 1000);
    await Promise.race([rename, Promise.resolve()]);
    expect(renameDone).toBe(true);
    expect(renameErr instanceof Uncertain).toBe(true);
    // Slow install must NOT be cut off at short command timeout.
    expect(installDone).toBe(false);

    const installCall = bh.calls.find((c) => c.name === declared(API.nodeInstallUpdate).name);
    expect(installCall).toBeDefined();
    installCall!.resolve({
      accepted: true,
      result: toBinary(UpdateSchema, create(UpdateSchema, { state: UpdateState.READY })),
    });
    await install;
    expect(installDone).toBe(true);
    settings.attach(undefined);
  } finally {
    clock.restore();
  }
});

test("blackhole ExitClient and ProjectClient isolate actions and unlock on timeout", async () => {
  const clock = installFakeClock();
  try {
    const bh = createBlackholeRemote({ mode: "blackhole" });
    const exits = new ExitClient();
    exits.attach(bh.remote);

    // Revoking grant 1 does not block revoking grant 2.
    let done1 = false;
    let done2 = false;
    const r1 = exits.revoke(new Uint8Array([1])).catch(() => {
      done1 = true;
    });
    const r2 = exits.revoke(new Uint8Array([2])).catch(() => {
      done2 = true;
    });
    await clock.advance(COMMAND_TIMEOUT + 1000);
    await Promise.race([Promise.all([r1, r2]), Promise.resolve()]);
    expect(done1).toBe(true);
    expect(done2).toBe(true);
    expect(exits.snapshot.pending).toBe(false);
    exits.attach(undefined);

    const projects = new ProjectClient();
    projects.attach(bh.remote, "node-1");
    projects.select(true, "/repo");
    // Slow worktree creation is not blocked by worktree list refresh and not cut off early.
    let wtDone = false;
    const wt = projects.create("feature", "main").then(
      () => {
        wtDone = true;
      },
      () => {
        wtDone = true;
      },
    );
    await clock.advance(COMMAND_TIMEOUT + 1000);
    expect(wtDone).toBe(false);
    const wtCall = bh.calls.find((c) => c.name === declared(API.worktreeAdd).name);
    expect(wtCall).toBeDefined();
    wtCall!.resolve({ accepted: true, result: new Uint8Array() });
    await wt;
    expect(wtDone).toBe(true);
    projects.attach(undefined);

    // Browser open times out to uncertain instead of hanging forever.
    const browser = new NativeBrowser();
    browser.attach(bh.remote);
    browser.select(true);
    browser.newTab();
    const tab = browser.snapshot.active!;
    const nav = browser.navigate(tab, "https://example.com/", "address");
    await clock.advance(COMMAND_TIMEOUT + 1000);
    await Promise.race([nav, Promise.resolve()]);
    expect(browser.snapshot.uncertain).toEqual([tab]);
    const openCall = bh.calls.find((c) => c.name === declared(API.browserOpen).name);
    openCall?.resolve({
      accepted: true,
      result: toBinary(BrowserTabSchema, create(BrowserTabSchema, { id: "tab-1" })),
    });
    browser.attach(undefined);
  } finally {
    clock.restore();
  }
});
