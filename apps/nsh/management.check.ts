import { expect, open, test } from "nsh/test";

const capture = false;

test("management intents update only the isolated Node's recorded data", async () => {
  const app = await open("../NodeProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1100,
    height: 760,
  });
  const state = () => JSON.parse(app.storage().client);
  await app.waitUntil(() => state().phase === "unpaired");
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  await app.keyboard.press("mod+shift+b");
  await app.waitUntil(
    () => !!app.storage()["management-done"] || !!app.storage()["management-error"],
  );
  expect(app.storage()["management-error"]).toBe(undefined);
  await app.press("id:usage-page");
  await app.waitUntil(
    () =>
      state().devices.some((d: { name: string }) => d.name === "Synthetic renamed phone") &&
      state().childDefaults?.agent === "fake" &&
      state().projectDefaults.some((p: { agent: string }) => p.agent === "fake") &&
      state().priceSource === "catalog" &&
      state().usageReady &&
      state().projects.length > 0,
  );
  expect(app.storage()["invalid-device-name"]).toBe("rejected");
  expect(app.storage()["keep-error"].includes("not temporary")).toBe(true);
  await app.press("id:usage-page");
  if (capture) await app.screenshot(".nsh/management-usage.png");
  await app.press("role:button[Settings]");
  await app.press("id:network-page");
  await app.press("role:button[Devices]");
  if (capture) await app.screenshot(".nsh/management-devices.png");
  await app.press("role:button[Settings]");
  await app.press("role:button[Agent-started sessions]");
  if (capture) await app.screenshot(".nsh/management-defaults.png");
  await app.keyboard.press("mod+shift+x");
  await app.waitUntil(() => !state().connected || !!app.storage()["revoke-done"], {
    timeout: 10000,
  });
}, 30000);
