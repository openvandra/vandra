import { expect, open, test } from "nsh/test";

async function start(mode: string) {
  const app = await open("./StartGuardProbe.tsx", {
    platform: "macos",
    width: 1100,
    height: 760,
    storage: { mode },
  });
  await app.waitFor("id:network-name");
  await app.type("id:network-name", "Field Notes");
  await app.press("id:start-network");
  return app;
}

test("Start waits for a slow local Node and requires confirmation before creating another", async () => {
  const app = await start("slow");
  await app.waitUntil(() => !!app.storage().probed || !!app.storage().starts);
  expect(app.storage().starts).toBeUndefined();
  await app.press("id:release");
  await app.waitFor("id:confirm-start-network");
  expect(app.storage().starts).toBeUndefined();
  await app.press("id:confirm-start-network");
  await app.waitUntil(() => app.storage().starts === "1");
});

test("a stalled local probe cannot hang Start or silently start a second Node", async () => {
  const app = await start("stalled");
  await app.waitUntil(() => !!app.storage().probed || !!app.storage().starts);
  expect(app.storage().starts).toBeUndefined();
  await app.waitFor("id:confirm-start-network", { timeout: 3000 });
  await app.press("id:release");
  await app.wait(100);
  expect(app.storage().starts).toBeUndefined();
});

test("failed owned connection stops the helper, refreshes existence and drops the app key", async () => {
  const app = await start("absent");
  const state = () => JSON.parse(app.storage().state || "{}");
  await app.waitUntil(() => app.storage().stops === "1" && !state().busy);
  await app.press("id:reattach");
  await app.waitUntil(() => app.storage().attached === "yes");
  expect([state().owned, state().exists, app.storage().connections]).toEqual([false, true, "1"]);
});
