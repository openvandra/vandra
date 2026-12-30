import { expect, open, test } from "nsh/test";

const contextButton = "role:button[Context: 110800 of 258400 tokens]";
const compactContextAction = "label:Compact /compact";
const menuButton = "label:Conversation actions";
const compactMenuItem = "role:menuitem[Compact]";

type ProbeOptions = {
  platform: "ios" | "macos";
  storage?: Record<string, string>;
};

async function start(opts: ProbeOptions) {
  const app = await open("./CompactProbe.tsx", {
    platform: opts.platform,
    ...(opts.platform === "macos" ? { width: 1100, height: 760 } : {}),
    storage: {
      "native-preferences": JSON.stringify({
        theme: "light",
        enterSends: true,
        pictureQuality: "auto",
        language: "en",
      }),
      ...opts.storage,
    },
  });
  await app.waitUntil(() => app.storage().ready === "yes", { timeout: 15_000 });
  return app;
}

const calls = (app: Awaited<ReturnType<typeof start>>): { id: string; node?: string }[] =>
  JSON.parse(app.storage()["compact-calls"] ?? "[]");

test("phone layout compacts from Context breakdown and session menu", async () => {
  const app = await start({ platform: "ios" });
  // Context breakdown inside the plus options sheet.
  await app.press("label:Options");
  await app.waitFor(contextButton);
  await app.press(contextButton);
  await app.waitFor(compactContextAction);
  await app.press(compactContextAction);
  await app.waitUntil(() => calls(app).length === 1);
  // Breakdown popover and options sheet close after pressing Compact.
  await app.waitUntil(() => app.count(compactContextAction) === 0);
  await app.waitUntil(() => app.count(contextButton) === 0);
  expect(calls(app)[0]).toEqual({ id: "s1", node: "node-1" });

  // Session menu in header.
  await app.press(menuButton);
  await app.waitFor(compactMenuItem);
  await app.press(compactMenuItem);
  await app.waitUntil(() => calls(app).length === 2);
  expect(calls(app)[1]).toEqual({ id: "s1", node: "node-1" });
});

test("Mac layout compacts from Context breakdown and session menu", async () => {
  const app = await start({ platform: "macos" });
  await app.waitFor(contextButton);
  await app.press(contextButton);
  await app.waitFor(compactContextAction);
  await app.press(compactContextAction);
  await app.waitUntil(() => calls(app).length === 1);
  await app.waitUntil(() => app.count(compactContextAction) === 0);
  expect(calls(app)[0]).toEqual({ id: "s1", node: "node-1" });

  await app.press(menuButton);
  await app.waitFor(compactMenuItem);
  await app.press(compactMenuItem);
  await app.waitUntil(() => calls(app).length === 2);
  expect(calls(app)[1]).toEqual({ id: "s1", node: "node-1" });
});

test("unsupported agent, missing native context, and elsewhere hide Compact", async () => {
  const cases: Record<string, string>[] = [{ compact: "no" }, { native: "" }, { elsewhere: "yes" }];
  for (const storage of cases) {
    const app = await start({ platform: "macos", storage });
    if (storage.elsewhere !== "yes") {
      await app.waitFor(contextButton);
      await app.press(contextButton);
      await app.waitFor("text:Context");
      expect(app.count(compactContextAction)).toBe(0);
      await app.keyboard.press("escape");
    }
    await app.press(menuButton);
    await app.waitFor("role:menuitem[Rename]");
    expect(app.count(compactMenuItem)).toBe(0);
  }
});

test("running session keeps Compact enabled so the Node decides (queues)", async () => {
  const app = await start({ platform: "macos", storage: { state: "running" } });
  await app.waitFor(contextButton);
  await app.press(contextButton);
  await app.waitFor(compactContextAction);
  await app.press(compactContextAction);
  await app.waitUntil(() => calls(app).length === 1);
});

test("busy session command and disconnected state disable Compact", async () => {
  const cases: Record<string, string>[] = [{ busy: "yes" }, { connected: "no" }];
  for (const storage of cases) {
    const app = await start({ platform: "macos", storage });
    await app.waitFor(contextButton);
    await app.press(contextButton);
    await app.waitFor(compactContextAction);
    await expect(app.press(compactContextAction)).rejects.toThrow("is disabled");
    expect(calls(app).length).toBe(0);
    await app.keyboard.press("escape");

    await app.press(menuButton);
    await app.waitFor(compactMenuItem);
    await expect(app.press(compactMenuItem)).rejects.toThrow("is disabled");
    expect(calls(app).length).toBe(0);
  }
});

test("Node rejection shows an error from both Context breakdown and session menu", async () => {
  const app = await start({ platform: "macos", storage: { result: "reject" } });
  await app.waitFor(contextButton);
  await app.press(contextButton);
  await app.waitFor(compactContextAction);
  await app.press(compactContextAction);
  await app.waitFor("text:Not done: Cannot compact now");

  const menuApp = await start({ platform: "macos", storage: { result: "reject" } });
  await menuApp.press(menuButton);
  await menuApp.waitFor(compactMenuItem);
  await menuApp.press(compactMenuItem);
  await menuApp.waitFor("text:Not done: Cannot compact now");
});

test("pressing Compact twice while in flight only sends once", async () => {
  const app = await start({ platform: "macos", storage: { result: "hold" } });
  await app.waitFor(contextButton);
  await app.press(contextButton);
  await app.waitFor(compactContextAction);
  await app.press(compactContextAction);
  await app.waitUntil(() => calls(app).length === 1);

  // Reopen Context breakdown while the first request is still pending: disabled.
  await app.press(contextButton);
  await app.waitFor(compactContextAction);
  await expect(app.press(compactContextAction)).rejects.toThrow("is disabled");
  expect(calls(app).length).toBe(1);

  // Same for the session menu while pending.
  const menuApp = await start({ platform: "macos", storage: { result: "hold" } });
  await menuApp.press(menuButton);
  await menuApp.waitFor(compactMenuItem);
  await menuApp.press(compactMenuItem);
  await menuApp.waitUntil(() => calls(menuApp).length === 1);
  await menuApp.press(menuButton);
  await menuApp.waitFor(compactMenuItem);
  await expect(menuApp.press(compactMenuItem)).rejects.toThrow("is disabled");
  expect(calls(menuApp).length).toBe(1);
});

test("switching conversations does not carry a compact error onto the other session", async () => {
  const secondRow = "id:sidebar-row:s2 >> role:button >> nth=0";

  // 1. Error already shown on s1 vanishes when switching to s2.
  const app = await start({ platform: "macos", storage: { result: "reject" } });
  await app.press(menuButton);
  await app.waitFor(compactMenuItem);
  await app.press(compactMenuItem);
  await app.waitFor("text:Not done: Cannot compact now");
  await app.press(secondRow);
  await app.waitUntil(() => app.storage()["opened-session"] === "s2");
  await app.waitUntil(() => app.count("text:Not done: Cannot compact now") === 0);

  // 2. Rejection from Context arriving after switching from s1 to s2 never shows on s2.
  const delayed = await start({ platform: "macos", storage: { result: "hold-reject" } });
  await delayed.waitFor(contextButton);
  await delayed.press(contextButton);
  await delayed.waitFor(compactContextAction);
  await delayed.press(compactContextAction);
  await delayed.waitUntil(() => calls(delayed).length === 1);
  await delayed.press(secondRow);
  await delayed.waitUntil(() => delayed.storage()["opened-session"] === "s2");
  await delayed.press("id:release-compact");
  await delayed.waitUntil(() => delayed.storage()["compact-settled"] === "yes");
  await delayed.wait(100);
  expect(delayed.count("text:Not done: Cannot compact now")).toBe(0);

  // 3. Rejection from session menu arriving after switching from s1 to s2 never shows on s2.
  const delayedMenu = await start({ platform: "macos", storage: { result: "hold-reject" } });
  await delayedMenu.press(menuButton);
  await delayedMenu.waitFor(compactMenuItem);
  await delayedMenu.press(compactMenuItem);
  await delayedMenu.waitUntil(() => calls(delayedMenu).length === 1);
  await delayedMenu.press(secondRow);
  await delayedMenu.waitUntil(() => delayedMenu.storage()["opened-session"] === "s2");
  await delayedMenu.press("id:release-compact");
  await delayedMenu.waitUntil(() => delayedMenu.storage()["compact-settled"] === "yes");
  await delayedMenu.wait(100);
  expect(delayedMenu.count("text:Not done: Cannot compact now")).toBe(0);
});

for (const action of [
  "Context",
  "Compact",
  "Archive",
  "Rename",
  "Fork from latest reply",
  "Add project",
  "Remove from sidebar",
  "Take over",
]) {
  test(`${action} reports an unknown outcome separately from a rejection`, async () => {
    const app = await start({
      platform: "macos",
      storage: { result: "uncertain", elsewhere: action === "Take over" ? "yes" : "no" },
    });
    if (action === "Context") {
      await app.press(contextButton);
      await app.press(compactContextAction);
    } else if (action === "Add project") {
      await app.keyboard.press("mod+k");
      await app.type("label:Search projects and conversations, or type a path", "/another");
      await app.keyboard.press("enter");
    } else if (action === "Remove from sidebar") {
      await app.press("id:sidebar-row:/synthetic/project >> role:button >> nth=0");
      await app.press("label:More for project");
      await app.press("role:menuitem[Remove from sidebar]");
    } else if (action === "Take over") {
      await app.press("role:button[Take over]");
    } else {
      await app.press(menuButton);
      await app.press(`role:menuitem[${action}]`);
      if (action === "Rename") {
        await app.type("id:conversation-title", " updated");
        await app.press("role:button[Rename]");
      }
    }
    await app.waitUntil(() => app.storage().unknown === "yes");
    await app.wait(100);
    const message = app.texts().join(" ");
    expect(message.includes("Node request failed")).toBe(false);
    expect(message.includes("Not done")).toBe(false);
    expect(message.includes("Could not complete action")).toBe(false);
    expect(message).toContain("Outcome unknown");
  });
}

for (const result of ["hold", "hold-reject"]) {
  test(`late takeover (${result}) stays with the original Node for a shared session ID`, async () => {
    const app = await start({
      platform: "macos",
      storage: { elsewhere: "yes", switching: "yes", result },
    });
    const takeOver = "role:button[Take over]";
    await app.press(takeOver);
    await app.waitUntil(() => app.storage()["recovery-started"] === "yes");
    await app.press("id:switch-node");
    await app.wait(100);
    await app.press("id:release-compact");
    await app.wait(100);
    expect(app.enabled(takeOver)).toBe(true);
    expect(app.texts().join(" ").includes("First recovery declined")).toBe(false);
  });
}

test("same project path on a different Node starts with its own search", async () => {
  const app = await start({ platform: "macos", storage: { switching: "yes" } });
  await app.press("id:sidebar-row:/synthetic/project >> role:button >> nth=0");
  await app.press("label:More for project");
  await app.press("role:menuitem[Open project]");
  await app.waitFor("id:project-search");
  await app.type("id:project-search", "private search");
  expect(app.value("id:project-search")).toBe("private search");
  await app.press("id:switch-node");
  await app.waitFor("text:Second machine");
  await app.waitUntil(() => app.count("id:project-search") === 0);
  await app.keyboard.press("mod+k");
  await app.waitFor("id:workspace-search");
  await app.type("label:Search projects and conversations, or type a path", "project");
  await app.keyboard.press("enter");
  await app.waitFor("id:project-search");
  await app.waitFor("text:Second machine");
  expect(app.value("id:project-search")).toBe("");
});

for (const result of ["hold", "hold-reject"]) {
  test(`late archive (${result}) cannot close or report errors on another Node with the same ID`, async () => {
    const app = await start({ platform: "macos", storage: { switching: "yes", result } });
    await app.press(menuButton);
    await app.press("role:menuitem[Archive]");
    await app.waitUntil(() => app.storage()["archive-started"] === "yes");
    await app.press("id:switch-node");
    await app.wait(100);
    await app.press("id:release-compact");
    await app.wait(100);
    expect(app.storage()["opened-session"] === "").toBe(false);
    expect(app.texts().join(" ").includes("First archive declined")).toBe(false);
  });
}
