import { expect, open, test } from "nsh/test";

const capture = false;
const desktop = false;

test("two isolated Networks pair and switching restores the first identity", async () => {
  const app = await open("../NetworkPairProbe.tsx", {
    platform: desktop ? "macos" : "ios",
    network: "live",
    width: desktop ? 1100 : 390,
    height: 760,
  });
  const state = () => JSON.parse(app.storage().client);
  await app.waitUntil(() => !!app.storage().invites && !!app.storage().client);
  const invites: string[] = JSON.parse(app.storage().invites);
  await app.paste("id:pair-link", { text: invites[0] });
  await app.press("id:pair");
  await app
    .waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 })
    .catch((cause) => {
      throw new Error(`${cause}: ${JSON.stringify(state())}`);
    });
  const first = { network: state().networkId, key: state().ownKey };
  const settings = async () => {
    if (!desktop) await app.press("label:Toggle Sidebar");
    await app.press("role:button[Settings]");
  };
  await settings();
  await app.press("role:button[Add Network]");
  await app.waitUntil(() => state().phase === "unpaired");
  await app.paste("id:pair-link", { text: invites[1] });
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  expect(state().networkId === first.network).toBe(false);
  expect(state().ownKey === first.key).toBe(false);
  if (capture) await app.screenshot(".nsh/networks-paired.png");
  await settings();
  await app.press("id:saved-networks");
  await app.press("role:option[Synthetic native test · 1]");
  await app.waitUntil(() => state().connected && state().networkId === first.network, {
    timeout: 15000,
  });
  expect(state().ownKey).toBe(first.key);
  await settings();
  await app.press("id:forget-network");
  await app.press("id:forget-network-confirm");
  await app.waitUntil(() => state().phase === "unpaired");
  await app.press("id:saved-networks");
  await app.press("role:option[Synthetic native test · 2]");
  await app.waitUntil(() => state().connected && state().networkId !== first.network, {
    timeout: 15000,
  });
});
