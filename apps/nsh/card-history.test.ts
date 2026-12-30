import { expect, open, test } from "nsh/test";

const note = "id:a2ui:region:note";
const copy = "id:a2ui:region:copy";
const submit = "id:a2ui:region:submit";
const second = "id:a2ui:second:note";
const draft = "Not submitted";
async function start(mode = "resync") {
  const app = await open("./CardPendingProbe.tsx", {
    platform: "macos",
    width: 1100,
    height: 940,
    storage: { mode },
  });
  await app.waitFor(note);
  await app.waitUntil(() => app.storage().ready === "yes");
  return app;
}

for (const [key, kind] of [
  ["2", "permission"],
  ["3", "questions"],
]) {
  test(`A card field keeps focus while a ${kind} request appears and disappears`, async () => {
    const app = await start("edit");
    const request = `id:${kind}-request`;
    await app.type(note, "note");
    await app.keyboard.press(`mod+shift+${key}`);
    await app.waitFor(request);
    await app.wait(150);
    await app.keyboard.press("a");
    expect(app.value(note)).toBe("notea");
    await app.keyboard.press("mod+shift+1");
    await app.waitUntil(() => app.count(request) === 0);
    await app.wait(150);
    await app.keyboard.press("b");
    expect(app.value(note)).toBe("noteab");
  });
}

for (const change of ["hidden", "replaced", "call", "unbound"]) {
  test(`The visible field submits the last edit after its writer is ${change}`, async () => {
    const app = await start("shared");
    await app.type(copy, "Final");
    expect(app.value(note)).toBe("Final");
    await app.press(`id:${change}`);
    if (change === "hidden") await app.waitUntil(() => app.count(copy) === 0);
    else await app.waitFor("text:Other field");
    if (change === "unbound") {
      expect(app.value(note)).toBe("Final");
      await app.type(copy, "New");
      await app.press("id:far");
      await app.waitUntil(() => !app.count(note));
      await app.scroll("id:transcript", -16000);
      await app.waitFor(copy);
      expect(app.value(copy)).toBe("New");
    }
    expect(app.value(note)).toBe("Final");
    await app.press(submit);
    await app.waitUntil(() => app.storage().submitted === "1");
    expect(app.storage().body).toBe("Selected: West (Note: Final)");
  }, 120000);
}

test("Opening a transcript with no recorded turns waits for its final batch", async () => {
  const app = await start("first");
  const early = [app.enabled(submit), app.enabled(note)];
  await app.press("id:other");
  await app.waitUntil(() => app.enabled(note));
  await app.type(note, draft);
  expect(app.value(note)).toBe(draft);
  expect(early).toEqual([false, false]);
});

test("A complete offline transcript remains editable", async () => {
  const app = await start();
  await app.press("id:offline");
  await app.waitFor("id:probe-offline");
  await app.type(note, draft);
  expect(app.value(note)).toBe(draft);
});

for (const twice of [false, true]) {
  test(`An interrupted history replay retains a missing card across ${twice ? "two disconnects" : "a disconnect"}`, async () => {
    const app = await start();
    await app.type(note, draft);
    if (twice) {
      await app.press("id:offline");
      await app.waitFor("id:probe-offline");
      await app.press("id:online");
      await app.waitUntil(() => !app.count("id:probe-offline"));
    }
    await app.press("id:missing");
    await app.waitUntil(() => app.count(note) === 1 && !app.enabled(note));
    expect(app.value(note)).toBe(draft);
    expect(app.enabled(submit)).toBe(false);
    await app.press("id:offline");
    await app.waitFor("id:probe-offline");
    await app.press("id:online");
    await app.press("id:other");
    await app.waitUntil(() => app.enabled(note));
    expect(app.value(note)).toBe(draft);
  });
}

test("An unfinished replay shows the draft and never enables controls or sends", async () => {
  const app = await start();
  await app.type(note, draft);
  await app.press("id:reset");
  const editable = !!app.count(note) && app.enabled(note);
  await app.press("id:partial");
  await app.waitFor(note);
  await app.wait(350);
  expect(app.value(note)).toBe(draft);
  expect([editable, app.enabled(note), app.enabled(submit)]).toEqual([false, false, false]);
  expect(app.texts()).toContain("Catching up");
  expect(app.accessibility(note)?.disabled).toBe(true);
  await app.press("id:offline");
  await app.waitFor("id:probe-offline");
  expect(app.enabled(note)).toBe(false);
  expect(app.value(note)).toBe(draft);
  expect(app.storage().submitted).toBe("0");
});

test("An invalid batch reports failure and a reconnect restores the draft", async () => {
  const app = await start();
  await app.type(note, draft);
  await app.press("id:invalid");
  await app.waitFor("id:probe-error");
  expect(app.enabled(note)).toBe(false);
  await app.press("id:offline");
  await app.waitFor("id:probe-offline");
  await app.press("id:online");
  await app.waitUntil(() => app.enabled(note) && !app.count("id:probe-error"));
  expect(app.value(note)).toBe(draft);
});

test("A changed epoch clears even a draft held during replay", async () => {
  const app = await start();
  await app.type(note, draft);
  await app.press("id:missing");
  await app.waitUntil(() => app.count(note) === 1 && !app.enabled(note));
  await app.press("id:epoch");
  expect(app.value(note)).toBe(draft);
  await app.press("id:other");
  await app.waitUntil(() => app.enabled(note));
  expect(app.value(note) ?? "").toBe("");
});

async function pendingReply() {
  const app = await start("two");
  await app.type(second, draft);
  await app.press("id:offline");
  await app.waitFor("id:probe-offline");
  await app.press("id:reply");
  await app.waitUntil(() => !app.count("id:probe-offline"));
  await app.waitUntil(() => app.texts().some((text) => text.includes("Selected: Confirm")));
  return app;
}
for (const first of ["numbered", "turn"]) {
  test(`The reply body cannot consume a neighboring draft (first record: ${first})`, async () => {
    const app = await pendingReply();
    const early = [app.count("text:Answered"), app.enabled(submit)];
    await app.press(`id:${first}`);
    await app.wait(150);
    const beforeQueue = app.enabled(second);
    await app.press("id:queue");
    await app.waitFor("id:a2ui-answered:publish:region");
    if (first === "numbered") {
      await app.waitFor("id:a2ui-answered:second:second");
      expect(app.enabled(second)).toBe(false);
      await app.press("id:turn");
    }
    await app.waitUntil(() => app.enabled(second));
    await app.press("id:far");
    await app.waitUntil(() => !app.count(second));
    await app.scroll("id:transcript", -16000);
    await app.waitFor(second);
    expect(app.value(second)).toBe(draft);
    expect(app.enabled(submit)).toBe(false);
    expect([...early, beforeQueue]).toEqual([0, false, false]);
  }, 120000);
}

test("An immediate click or stale client action cannot outrun the turn mirror", async () => {
  const app = await pendingReply();
  const enabled = app.enabled(submit);
  if (enabled) await app.press(submit);
  await app.press("id:queue");
  await app.press("id:direct");
  await app.waitUntil(() => Boolean(app.storage().attempt));
  expect([enabled, app.storage().attempt, app.storage().submitted]).toEqual([
    false,
    "blocked",
    "0",
  ]);
  expect(app.count("text:Answered")).toBe(0);
  await app.press("id:turn");
  await app.waitFor("id:a2ui-answered:publish:region");
  expect(app.value(second)).toBe(draft);
});

test("Partial replay cannot overwrite the draft of a rebound field", async () => {
  const app = await start("replay");
  await app.waitFor("text:Other field");
  await app.type(copy, draft);
  await app.press("id:missing");
  await app.waitUntil(() => app.count(copy) === 1 && !app.enabled(copy));
  await app.press("id:partial");
  expect(app.count("text:Final note")).toBe(0);
  expect(app.value(copy)).toBe(draft);
  const editable = app.enabled(note);
  if (editable) await app.type(note, "X");
  await app.press("id:other");
  await app.waitUntil(() => app.enabled(copy));
  expect(app.value(copy)).toBe(draft);
  expect(editable).toBe(false);
  expect(app.value(note) ?? "").toBe("");
});

for (const mode of ["signedOut", "rejected"]) {
  test(`A card first shown disabled retains its first edit after unlocking (${mode})`, async () => {
    const app = await start(mode);
    const unlock = mode === "signedOut" ? "id:unlock" : "id:a2ui-edit:publish:region";
    await app.waitFor(unlock);
    expect(app.enabled(note)).toBe(false);
    await app.press(unlock);
    await app.waitUntil(() => app.enabled(note));
    await app.type(note, draft);
    expect(app.value(note)).toBe(draft);
    await app.press("id:rebind");
    await app.wait(200);
    expect(app.value(note)).toBe(draft);
    await app.press("id:missing");
    await app.waitUntil(() => !app.count(note));
    await app.press("id:other");
    await app.waitFor(note);
    expect(app.value(note)).toBe(draft);
  });
}

async function hideDraft() {
  const app = await start("shared");
  await app.press("id:rebind");
  await app.waitFor("text:Other field");
  await app.type(note, draft);
  await app.press("id:solo");
  await app.waitUntil(() => !app.count(note));
  return app;
}

test("An edit in a hidden field survives editing a different field", async () => {
  const app = await hideDraft();
  await app.type(copy, "Other");
  await app.press("id:other");
  await app.waitFor(note);
  expect([app.value(note), app.value(copy)]).toEqual([draft, "Other"]);
});

test("A hidden edit is not included in a reply", async () => {
  const app = await hideDraft();
  await app.press(submit);
  await app.waitUntil(() => app.storage().submitted === "1");
  expect(app.storage().body).toBe("Selected: West");
});

test("A synchronized tail without the card keeps its earlier draft in the same epoch", async () => {
  const app = await start();
  await app.type(note, draft);
  await app.press("id:tail");
  await app.waitUntil(() => !app.count(note));
  await app.waitFor("id:probe-page");
  await app.press("id:older");
  await app.waitFor(note);
  expect(app.enabled(note)).toBe(true);
  expect(app.value(note)).toBe(draft);
});

test("An update without its earlier creation cannot be edited or sent under the update ID", async () => {
  const app = await start("page");
  await app.waitFor("id:probe-page");
  await app.waitFor("id:a2ui-card:update:region");
  const before = [app.enabled(note), app.enabled(submit), app.accessibility(note)?.disabled];
  await app.press("id:direct");
  await app.waitUntil(() => Boolean(app.storage().attempt));
  await app.press("id:older");
  await app.waitFor("id:a2ui-card:publish:region");
  expect([...before, app.storage().attempt, app.storage().submitted]).toEqual([
    false,
    false,
    true,
    "blocked",
    "0",
  ]);
  await app.type(note, draft);
  await app.press(submit);
  await app.waitUntil(() => app.storage().submitted === "1");
  expect(app.storage().body).toBe(`Selected: West (Note: ${draft})`);
});

test("An upload cannot release a reply after the creation falls out of history", async () => {
  const app = await open("./CardPendingProbe.tsx", {
    platform: "macos",
    width: 1100,
    height: 940,
    storage: { mode: "upload" },
  });
  await app.waitFor("id:a2ui:region:root");
  await app.press("id:a2ui:region:root");
  await app.waitFor("text:Waiting");
  await app.press("id:tail");
  await app.waitFor("id:a2ui-card:update:region");
  await app.press("id:release");
  await app.waitUntil(() => app.storage().released === "yes");
  await app.wait(350);
  expect(app.storage().submitted).toBe("0");
});

test("Removing a field discards its old value even without another keystroke", async () => {
  const app = await start("shared");
  await app.press("id:rebind");
  await app.waitFor("text:Other field");
  await app.type(copy, draft);
  expect(app.value(copy)).toBe(draft);
  await app.press("id:replaced");
  // The replacement text has the same component ID as the old editor.
  await app.waitUntil(() => app.value(copy) !== draft);
  await app.press("id:missing");
  await app.waitUntil(() => !app.count(note));
  await app.press("id:other");
  await app.waitFor(copy);
  expect(app.value(copy) ?? "").toBe("");
  await app.type(copy, "New");
  expect(app.value(copy)).toBe("New");
});
