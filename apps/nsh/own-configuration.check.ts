import { expect, open, test } from "nsh/test";

const capture = false;
test("own configuration follows the Node and reconciles an unknown outcome", async () => {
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
  await app.press("role:button[Settings]");
  await app.press("id:providers-page");
  await app.press("role:button[Synthetic Node]");
  await app.keyboard.press("mod+shift+u");
  await app.press("role:switch[Fake agent]");
  await app.waitUntil(() => state().agents[0].ownOff === true);
  await app.waitUntil(() => state().ownCommands.fake?.phase === "uncertain");
  if (capture) await app.screenshot(".nsh/own-configuration-uncertain.png");
  await app.press("role:button[Check again]");
  await app.waitUntil(() => state().ownCommands.fake?.phase === "accepted");
  await app.press("role:switch[Fake agent]");
  await app.waitUntil(() => state().agents[0].ownOff === false);
  expect(state().ownCommands.fake.phase).toBe("accepted");
}, 30000);
