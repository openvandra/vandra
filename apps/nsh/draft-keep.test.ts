import { expect, open, test } from "nsh/test";

type App = Awaited<ReturnType<typeof open>>;

const probe = "./DraftKeepProbe.tsx";
const editor = "id:message:editor";
const desktop = { platform: "macos" as const, width: 1100, height: 760 };
const stored = (app: App, account = "primary") =>
  String(app.storage()[`native-drafts:${account}`] ?? "");
const written = async (app: App) => (await app.value(editor)) ?? "";

for (const [how, leave] of [
  ["is sent to the background", (app: App) => app.setLifecycle("background")],
  ["quits", (app: App) => app.quitRequest()],
] as const)
  test(`what was just written is there again after the app ${how}`, async () => {
    // Time stands still: no timer can have stored it.
    const app = await open(probe, { ...desktop, clock: {} });
    await app.waitFor(editor);
    await app.type(editor, "Written last");
    expect(stored(app)).toBe("");
    await leave(app);
    expect(stored(app)).toContain("Written last");
    const again = await open(probe, { ...desktop, storage: app.storage() });
    await again.waitFor("Written last");
  });

for (const box of ["a conversation", "the home page"])
  test(`a message sent from ${box} is at once in neither the box nor the store`, async () => {
    const app = await open(probe, { ...desktop, clock: {} });
    await app.waitFor(editor);
    if (box === "a conversation") {
      await app.press("id:sidebar-row:first >> role:button >> nth=0");
      await app.waitFor("label:Conversation actions");
    }
    await app.type(editor, "Synthetic message");
    await app.setLifecycle("inactive");
    await app.setLifecycle("active");
    expect(stored(app)).toContain("Synthetic message");
    await app.press("role:button[Send]");
    expect(app.storage().sent).toBe("Synthetic message");
    expect(stored(app)).toBe("[]");
    expect(await written(app)).toBe("");
  });

for (const box of ["a conversation", "the home page"])
  test(`what is written while a message from ${box} is on its way is kept`, async () => {
    const app = await open(probe, { ...desktop, storage: { "written-since": "yes" } });
    await app.waitFor(editor);
    if (box === "a conversation") {
      await app.press("id:sidebar-row:first >> role:button >> nth=0");
      await app.waitFor("label:Conversation actions");
    }
    await app.type(editor, "Synthetic message");
    await app.press("role:button[Send]");
    await app.waitUntil(() => app.storage().sent === "Synthetic message");
    await app.wait(500);
    expect(stored(app)).toContain("Written since");
    expect(stored(app)).not.toContain("Synthetic message");
  });

test("a box empties when its message was delivered, unless words came meanwhile", async () => {
  const app = await open("./DraftBoxProbe.tsx", desktop);
  await app.press("id:load");
  await app.press("id:write");
  await app.press("id:send");
  await app.press("id:deliver");
  await app.waitFor("Box: .");
  await app.press("id:write");
  await app.press("id:send");
  await app.press("id:dictated");
  await app.press("id:deliver");
  await app.waitFor("Box: Sent and dictated.");
  await app.waitUntil(() => String(app.storage().drafts).includes("Sent and dictated"));
});

test("drafts read while a sent message is edited come once the edit is over", async () => {
  const kept = [{ key: "one/laptop/first", ms: 1, value: [{ text: "Kept" }] }];
  const app = await open("./DraftBoxProbe.tsx", {
    ...desktop,
    storage: { drafts: JSON.stringify(kept) },
  });
  await app.press("id:edit");
  await app.press("id:load");
  await app.wait(100);
  expect(app.count("Box: .")).toBe(1);
  await app.press("id:cancel");
  await app.waitFor("Box: Kept.");
});

async function forget(app: App) {
  await app.press("role:button[Settings]");
  await app.press("id:forget-network");
  await app.press("id:forget-network-confirm");
}

test("a pairing is forgotten though its drafts cannot be deleted, and no other shows them", async () => {
  const app = await open(probe, { ...desktop, storage: { "refuse-empty": "yes" } });
  await app.type(editor, "Of the first Network");
  await app.waitUntil(() => stored(app).includes("Of the first Network"));
  await forget(app);
  await app.waitFor("id:pair-link");
  expect(app.storage()["refuse-empty"]).toBe("done");
  expect(stored(app)).toContain("Of the first Network");
  const paired = await open(probe, { ...desktop, storage: { ...app.storage(), network: "three" } });
  await paired.waitUntil(() => paired.storage()["active-account"] === "primary");
  await paired.wait(100);
  expect(await written(paired)).toBe("");
});

test("a pairing that cannot be deleted keeps what was written", async () => {
  const app = await open(probe, { ...desktop, storage: { "refuse-forget": "yes" } });
  await app.type(editor, "Of the first Network");
  await app.waitUntil(() => stored(app).includes("Of the first Network"));
  await forget(app);
  await app.waitFor("Error: Synthetic keychain failure");
  expect(app.count("id:pair-link")).toBe(0);
  expect(stored(app)).toContain("Of the first Network");
  const again = await open(probe, { ...desktop, storage: app.storage() });
  await again.waitFor("Of the first Network");
});

test("a Network paired in another's place does not show what was written there", async () => {
  const app = await open(probe, desktop);
  await app.type(editor, "Of the first Network");
  await app.waitUntil(() => stored(app).includes("Of the first Network"));
  // As though the drafts had been left behind.
  const other = await open(probe, { ...desktop, storage: { ...app.storage(), network: "three" } });
  await other.waitUntil(() => other.storage()["active-account"] === "primary");
  await other.wait(100);
  expect(await written(other)).toBe("");
  const same = await open(probe, { ...desktop, storage: app.storage() });
  await same.waitFor("Of the first Network");
});

test("two saved Networks each keep their own drafts while the user changes between them", async () => {
  const app = await open(probe, { platform: "ios" });
  const settings = async () => {
    await app.press("label:Toggle Sidebar");
    await app.press("role:button[Settings]");
    await app.waitUntil(() => !app.shows("Search"));
  };
  await app.waitFor(editor);
  await app.type(editor, "Of the first Network");
  await settings();
  await app.press("role:button[Add Network]");
  await app.waitUntil(() => app.storage()["active-account"] !== "primary");
  const second = String(app.storage()["active-account"]);
  await app.waitFor(editor);
  expect(await written(app)).toBe("");
  await app.type(editor, "Second Network's");
  await settings();
  await app.press("id:saved-networks");
  await app.press("role:option[Network]");
  await app.waitUntil(() => app.storage()["active-account"] === "primary");
  await app.waitFor("Of the first Network");
  expect(stored(app)).not.toContain("Second Network's");
  expect(stored(app, second)).toContain("Second Network's");
  expect(stored(app, second)).not.toContain("Of the first Network");
});
