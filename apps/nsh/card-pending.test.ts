import { expect, open, test } from "nsh/test";

const button = "id:a2ui:region:root";
const notice = "id:pending-message:failed";
const stopped = "This card was already answered. This reply was not sent.";
const remove = "role:button[Remove]";
const view = "role:button[View card]";
const retry = "id:a2ui-retry:publish:region";

async function start(mode = "failed") {
  const app = await open("./CardPendingProbe.tsx", {
    platform: "macos",
    width: 1000,
    height: 640,
    storage: { mode },
  });
  await app.waitUntil(() => app.storage().ready === "yes", { timeout: 10000 });
  await app.waitFor(button);
  await app.press(button);
  await app.waitFor(mode === "upload" ? "text:Waiting" : "text:Not sent");
  return app;
}
type App = Awaited<ReturnType<typeof start>>;

const picker = "id:session-model";
const sendNow = "id:queue:7 >> label:Send now";

async function openAccounts(mode: string) {
  const app = await open("./CardPendingProbe.tsx", {
    platform: "macos",
    width: 1100,
    height: 940,
    storage: { mode },
  });
  await app.waitUntil(() => app.storage().ready === "yes", { timeout: 10000 });
  await app.waitFor(picker);
  return app;
}

async function switchAccount(app: App) {
  await app.press(picker);
  await app.waitFor("Work");
  await app.press("Work");
  await app.waitFor("Work model");
  await app.press("Work model");
  await app.waitUntil(() => app.storage().target === "work");
}

test("Settings preserve a switch and its late rejection in the original session", async () => {
  const app = await openAccounts("switch");
  const reported = () => app.texts().some((line) => line.includes("Account change rejected"));
  await app.waitFor(sendNow);
  await switchAccount(app);
  await app.press("id:settings");
  await app.waitFor("id:settings-dark");
  expect(app.count(picker)).toBe(0);
  await app.press("id:back");
  await app.waitFor("id:queue:7");
  expect(app.count(sendNow)).toBe(0);
  expect(app.enabled(picker)).toBe(false);
  await app.press("id:settings");
  await app.waitFor("id:settings-dark");
  await app.press("id:reject");
  await app.press("id:back");
  await app.waitUntil(reported);
  await app.waitFor(sendNow);
  await app.press("id:away");
  await app.waitUntil(() => !app.count("id:queue:7"));
  expect(reported()).toBe(false);
  await app.press("id:back");
  await app.waitUntil(reported);
});

for (const outcome of ["reject", "unknown"]) {
  test(`Account switch (${outcome}) blocks Send now and reports back after navigation`, async () => {
    const app = await openAccounts("switch");
    const message = outcome === "reject" ? "Account change rejected" : "Outcome unknown";
    const reported = () => app.texts().some((line) => line.includes(message));
    await app.waitFor(sendNow);
    await switchAccount(app);
    await app.waitUntil(() => !app.count(sendNow));
    expect(app.count("id:queue:7")).toBe(1);
    await app.press("id:away");
    await app.waitUntil(() => !app.count("id:queue:7"));
    if (outcome === "unknown") {
      await app.press("id:unknown");
      await app.wait(150);
      expect(reported()).toBe(false);
    }
    await app.press("id:back");
    await app.waitFor("id:queue:7");
    if (outcome === "reject") {
      expect(app.count(sendNow)).toBe(0);
      await app.press("id:reject");
    }
    await app.waitUntil(reported);
    await app.waitFor(sendNow);
  });
}

test("An upload drains one card reply before the delayed account switch settles", async () => {
  const app = await openAccounts("switch-upload");
  expect(app.enabled(picker)).toBe(false);
  await app.press(button);
  await app.waitFor("text:Waiting");
  expect(app.storage().submitted).toBe("0");
  await app.press("id:release");
  await app.waitUntil(() => app.storage().uploaded === "yes" && app.storage().submitted === "1");
  expect(app.storage().body).toBe("Selected: West");
  expect(app.enabled(picker)).toBe(false);
  await app.press("id:accept");
  await app.waitUntil(() => app.enabled(picker));
  await switchAccount(app);
  expect(app.enabled(button)).toBe(false);
  await app.press("id:complete");
  await app.waitUntil(() => app.enabled(picker));
  await app.wait(200);
  expect(app.storage().submitted).toBe("1");
});

function noBypass(app: App) {
  expect(app.count("role:button[Retry]")).toBe(0);
  expect(app.count("role:button[Edit]")).toBe(0);
  expect(app.count("role:button[Dismiss notice]")).toBe(0);
  expect(app.count(remove)).toBe(1);
}
async function dismiss(app: App) {
  await app.press(remove);
  await app.waitUntil(() => app.count(notice) === 0, { timeout: 2000 });
  expect(app.storage().submitted).toBe("0");
  expect(app.value("id:message:editor") ?? "").toBe("");
}
for (const source of ["answer", "history"]) {
  test(`Conversation removes a failed local card reply without retry or edit after a remote ${source}`, async () => {
    const app = await start();
    await app.press(`id:${source}`);
    await app.waitFor("text:Answered");
    await app.waitFor(notice);
    noBypass(app);
    expect(app.count(view)).toBe(0);
    expect(app.texts()).toContain(stopped);
    await dismiss(app);
    expect(app.enabled(button)).toBe(false);
  });
}

test("Conversation only offers removal for a failed local reply with no loaded card", async () => {
  const app = await start();
  await app.press("id:missing");
  await app.waitFor(notice);
  noBypass(app);
  expect(app.count(view)).toBe(0);
  expect(app.texts().includes(stopped)).toBe(false);
  await dismiss(app);
});

for (const mode of ["near", "far"]) {
  test(`Conversation jumps to the failed card inside its turn after scrolling ${mode}`, async () => {
    const app = await start();
    await app.press(`id:${mode}`);
    // Appending messages follows the end, including the pending shelf.
    await app.wait(300);
    expect(app.count(view)).toBe(1);
    expect(app.count(remove)).toBe(1);
    expect(app.count("role:button[Edit]")).toBe(0);
    expect(app.count("role:button[Retry]")).toBe(app.count(retry));
    await app.press(view);
    await app.waitFor(retry);
    await app.wait(400);
    const box = app.layout("id:transcript")!;
    const target = app.layout(button)!;
    expect(target.y >= box.y && target.y + target.height <= box.y + box.height).toBe(true);
    expect(app.count(notice)).toBe(0);
    await app.press(retry);
    await app.waitUntil(() => app.storage().submitted === "1", { timeout: 2500 });
  });
}

for (const outcome of ["answer", "history", "other"]) {
  test(`Conversation checks the original card when the upload releases the FIFO (${outcome})`, async () => {
    const app = await start("upload");
    await app.press(`id:${outcome}`);
    if (outcome !== "other") await app.waitFor("text:Answered");
    await app.press("id:release");
    await app.waitUntil(() => app.storage().released === "yes", { timeout: 2000 });
    await app.wait(350);
    if (outcome === "other") {
      expect(app.storage().submitted).toBe("1");
      return;
    }
    expect(app.storage().submitted).toBe("0");
    expect(app.texts()).toContain(stopped);
    noBypass(app);
    expect(app.count(view)).toBe(0);
    await dismiss(app);
  });
}

test("Conversation removes a waiting reply before release without sending or unlocking the remote answer", async () => {
  const app = await start("upload");
  await app.press("id:answer");
  await app.waitFor("text:Answered");
  await app.waitFor(remove);
  noBypass(app);
  expect(app.texts()).toContain(stopped);
  await dismiss(app);
  await app.press("id:release");
  await app.waitUntil(() => app.storage().released === "yes", { timeout: 2000 });
  await app.wait(350);
  expect(app.storage().submitted).toBe("0");
  expect(app.enabled(button)).toBe(false);
});

test("Removing an offscreen failed card releases its local lock without editing the composer", async () => {
  const app = await start();
  await app.press("id:far");
  await app.waitFor(view);
  await dismiss(app);
  // The Mac driver delivers this long scroll as a sequence of native events.
  await app.scroll("id:transcript", -30000);
  await app.waitFor(button);
  expect(app.enabled(button)).toBe(true);
  expect(app.count(retry)).toBe(0);
}, 120000);

test("ordinary local failures keep Retry and Edit even with a matching ui id", async () => {
  const app = await open("./CardPendingProbe.tsx", {
    platform: "macos",
    width: 1000,
    height: 640,
    storage: { mode: "ordinary" },
  });
  await app.waitUntil(() => app.storage().ready === "yes");
  await app.waitFor(button);
  expect(app.enabled(button)).toBe(true);
  expect(app.count("role:button[Retry]")).toBe(1);
  await app.press("role:button[Edit]");
  expect(app.value("id:message:editor")).toBe("Ordinary message");
});

test("Conversation restores an unsent edit after recycling and sends the restored value", async () => {
  const app = await open("./CardPendingProbe.tsx", {
    platform: "macos",
    width: 1000,
    height: 640,
    storage: { mode: "edit" },
  });
  const field = "id:a2ui:region:note";
  await app.waitFor(field);
  await app.type(field, "Keep this");
  expect(app.value(field)).toBe("Keep this");
  await app.press("id:far");
  await app.waitUntil(() => app.count(field) === 0);
  await app.scroll("id:transcript", -30000);
  await app.waitFor(field);
  expect(app.value(field)).toBe("Keep this");
  await app.press("id:a2ui:region:submit");
  await app.waitUntil(() => app.storage().submitted === "1");
  expect(app.storage().body).toBe("Selected: West (Note: Keep this)");
}, 120000);

test("A durable rejection offers a jump in overscan and disappears on a matching turn", async () => {
  const app = await open("./CardPendingProbe.tsx", {
    platform: "macos",
    width: 1000,
    height: 640,
    storage: { mode: "durable" },
  });
  await app.waitFor(retry);
  await app.press("id:near");
  await app.waitFor(view);
  await app.press(view);
  await app.waitUntil(() => app.count(view) === 0);
  await app.press("id:projected");
  await app.waitFor("text:Answered");
  expect(app.count("id:pending-message:uncertain")).toBe(0);
});

for (const change of ["delete", "reset"]) {
  test(`Unsubmitted card edits are discarded after ${change}`, async () => {
    const app = await open("./CardPendingProbe.tsx", {
      platform: "macos",
      width: 1000,
      height: 640,
      storage: { mode: "edit" },
    });
    const field = "id:a2ui:region:note";
    await app.waitFor(field);
    await app.type(field, "Private");
    await app.press(`id:${change}`);
    if (change === "delete") {
      await app.waitUntil(() => app.count(field) === 0);
      await app.press("id:other");
    }
    await app.waitFor(field);
    await app.waitUntil(() => !app.value(field));
    expect(app.enabled(field)).toBe(true);
    expect(app.storage().submitted).toBe("0");
  });
}

test("Two editors for one path restore and submit only the final edit after repeated recycling", async () => {
  const app = await open("./CardPendingProbe.tsx", {
    platform: "macos",
    width: 1000,
    height: 640,
    storage: { mode: "shared" },
  });
  const first = "id:a2ui:region:note";
  const last = "id:a2ui:region:copy";
  await app.waitFor(first);
  await app.type(first, "Draft");
  expect(app.value(last)).toBe("Draft");
  await app.type(last, "Final");
  const final = app.value(last)!;
  expect(final).toContain("Final");
  expect(app.value(first)).toBe(final);
  await app.press("id:far");
  for (let pass = 0; pass < 3; pass++) {
    if (pass) await app.scroll("id:transcript", 16000);
    await app.waitUntil(() => app.count(first) === 0);
    await app.scroll("id:transcript", -16000);
    await app.waitFor(first);
    expect([app.value(first), app.value(last)]).toEqual([final, final]);
  }
  await app.press("id:a2ui:region:submit");
  await app.waitUntil(() => app.storage().submitted === "1");
  expect(app.storage().body).toBe(`Selected: West (Final note: ${final})`);
}, 240000);

test("A reply stopped before dispatch has no warning about cancelling a possible delivery", async () => {
  const app = await open("./CardPendingProbe.tsx", {
    platform: "macos",
    width: 1000,
    height: 640,
    storage: { mode: "unverified" },
  });
  await app.waitFor(button);
  await app.waitFor("id:a2ui-answered:publish:region");
  expect(app.texts().includes("Uncertain")).toBe(false);
  expect(app.texts()).toContain("Not sent");
  expect(app.count(retry)).toBe(0);
  await app.press("id:far");
  await app.waitFor("id:pending-message:uncertain");
  expect(app.texts().join(" ")).toContain("Could not verify the latest replies");
  expect(app.texts().join(" ").includes("Dismissing does not cancel")).toBe(false);
  expect(app.storage().submitted).toBe("0");
});

test("A partial history batch in the same epoch preserves the local card draft", async () => {
  const app = await open("./CardPendingProbe.tsx", {
    platform: "macos",
    width: 1000,
    height: 640,
    storage: { mode: "resync" },
  });
  const field = "id:a2ui:region:note";
  await app.waitFor(field);
  await app.type(field, "Not submitted");
  expect(app.value(field)).toBe("Not submitted");
  await app.press("id:missing");
  await app.waitUntil(() => app.count(field) === 1 && !app.enabled(field));
  expect(app.value(field)).toBe("Not submitted");
  expect(app.enabled("id:a2ui:region:submit")).toBe(false);
  await app.press("id:other");
  await app.waitUntil(() => app.enabled(field));
  expect(app.value(field)).toBe("Not submitted");
});

test("Rebinding the last editor keeps the draft on its original visible path", async () => {
  const app = await open("./CardPendingProbe.tsx", {
    platform: "macos",
    width: 1000,
    height: 640,
    storage: { mode: "shared" },
  });
  const first = "id:a2ui:region:note";
  const last = "id:a2ui:region:copy";
  await app.waitFor(first);
  await app.type(first, "Draft");
  await app.type(last, "Final");
  const final = app.value(last)!;
  expect(final).toContain("Final");
  expect(app.value(first)).toBe(final);
  await app.press("id:rebind");
  await app.waitFor("text:Other field");
  expect([app.value(first), app.value(last) ?? ""]).toEqual([final, ""]);
  await app.press("id:far");
  await app.waitUntil(() => app.count(first) === 0);
  await app.scroll("id:transcript", -16000);
  await app.waitFor(first);
  expect([app.value(first), app.value(last) ?? ""]).toEqual([final, ""]);
  await app.press("id:a2ui:region:submit");
  await app.waitUntil(() => app.storage().submitted === "1");
  expect(app.storage().body).toBe(`Selected: West (Note: ${final})`);
}, 120000);
