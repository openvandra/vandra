import { expect, open, test } from "nsh/test";

const capture = false;
test("pairing decisions control synthetic device arrivals", async () => {
  const app = await open("../NodeProbe.tsx", {
    platform: "macos",
    network: "live",
    width: 1100,
    height: 760,
  });
  const state = () => JSON.parse(app.storage().client);
  const held = () => JSON.parse(app.storage()["network-settings"] || "{}");
  const joining = () => JSON.parse(app.storage().joining || "{}");
  await app.waitUntil(() => state().phase === "unpaired");
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  const before = state().devices.length;
  await app.press("id:pair-device-page");
  await app.waitUntil(() => !!held().invite);
  await app.keyboard.press("mod+shift+j");
  await app.waitUntil(() => held().pairings?.length === 1, { timeout: 15000 });
  expect(joining().connected).toBe(false);
  if (capture) await app.screenshot(".nsh/pair-device-approval.png");
  await app.scroll("id:pair-device", 700);
  if (capture) await app.screenshot(".nsh/pair-device-approval.png");
  await app.press("role:button[Allow]");
  await app.waitUntil(() => joining().connected && state().devices.length === before + 1, {
    timeout: 15000,
  });
  if (capture) {
    const settledAt = Date.now() + 3000;
    await app.waitUntil(() => Date.now() >= settledAt);
    await app.screenshot(".nsh/pair-device-arrival-settled.png");
  }
  // An allowed invite is spent. Obtain a fresh one for the independent denial.
  const previousInvite = held().invite.links[0];
  await app.press("id:network-page");
  await app.press("id:pair-device-page");
  await app.waitUntil(() => held().invite?.links[0] !== previousInvite);
  await app.keyboard.press("mod+shift+j");
  await app.waitUntil(() => held().pairings?.length === 1 || !!joining().error, { timeout: 15000 });
  expect(joining().error).toBe("");
  await app.scroll("id:pair-device", 700);
  await app.press("role:button[Deny]");
  await app.waitUntil(() => !!joining().error, { timeout: 15000 });
  expect(joining().connected).toBe(false);
  expect(state().devices.length).toBe(before + 1);
}, 60000);
