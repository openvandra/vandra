import { expect, open, test } from "nsh/test";

const capture = false;
test("bridge accounts keep a lost outcome until the fake Node confirms it", async () => {
  const app = await open("./BridgeProbe.tsx", { platform: "macos", width: 960, height: 760 });
  const state = () => JSON.parse(app.storage().bridge || "{}");
  await app.press("role:button[Find accounts]");
  await app.waitUntil(() => state().machines?.length === 1);
  await app.press("id:bridge-source");
  await app.press("Synthetic Node · Synthetic agent");
  await app.press("role:button[Use account]");
  await app.waitUntil(() => state().phase === "uncertain");
  if (capture) await app.screenshot(".nsh/bridge-uncertain.png");
  await app.press("role:button[Check bridge outcome]");
  await app.waitUntil(() => state().phase === "ready");
  expect(state().provider).toBe("synthetic-bridge-1");
  expect(state().kept).toBe(1);
  await app.press("id:bridge-source");
  await app.press("Synthetic Node · Synthetic agent · Synthetic provider");
  await app.press("role:button[Use account]");
  await app.waitUntil(() => state().provider === "synthetic-bridge-2");
  if (capture) await app.screenshot(".nsh/bridge-provider.png");
});
