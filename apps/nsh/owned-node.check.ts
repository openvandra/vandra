import { expect, open, test } from "nsh/test";

const capture = false;

test("owned Node app key reaches sessions and the synthetic agent without pairing", async () => {
  const app = await open("../OwnedNodeProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1100,
    height: 760,
  });
  const state = () => JSON.parse(app.storage()["owned-client"]);
  await app.waitUntil(() => state().phase === "unpaired");
  if (capture) await app.screenshot(".nsh/new-network.png");
  await app.type("id:network-name", "Synthetic Network");
  await app.press("id:start-network");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  expect(state().agents).toEqual(["fake"]);
  await app.press("role:button[New conversation] >> nth=0");
  await app.type("id:message:editor", "say My isolated Network works.");
  await app.press("id:message:submit");
  await app.waitUntil(() => state().replies.includes("My isolated Network works."), {
    timeout: 15000,
  });
  await app.type("id:message:editor", "wait");
  await app.press("id:message:submit");
  await app.waitUntil(() => state().running);
  await app.press("id:message:submit");
  await app.waitUntil(() => !state().running, { timeout: 15000 });
  if (capture) await app.screenshot(".nsh/owned-network.png");
});
