import { expect, open, test } from "nsh/test";

const capture = false;

test("Network settings mirror password changes, rename, invites and Node configuration", async () => {
  const app = await open("../NodeProbe.tsx", {
    platform: "macos",
    network: "live",
    width: 1100,
    height: 760,
  });
  const state = () => JSON.parse(app.storage().client);
  const held = () => JSON.parse(app.storage()["network-settings"]);
  await app.waitUntil(() => state().phase === "unpaired");
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  await app.press("label:Settings");
  if (capture) await app.screenshot(".nsh/area-general.png");
  await app.press("role:button[Language]");
  if (capture) await app.screenshot(".nsh/rail-language.png");
  await app.press("English");
  await app.waitUntil(
    () => JSON.parse(app.storage()["native-preferences"] || "{}").language === "en",
  );
  await app.press("id:pair-device-page");
  await app.waitUntil(() => !!held().invite && !held().pending);
  if (capture) await app.screenshot(".nsh/rail-connect-phone.png");
  await app.press("label:Rename Network");
  await app.clear("id:rename-network");
  await app.type("id:rename-network", "Synthetic renamed Network");
  await app.press("role:button[Save]");
  await app.waitUntil(() => state().networkName === "Synthetic renamed Network");
  await app.press("id:network-page");
  await app.press("id:network-machine >> nth=0");
  await app.press("role:button[Password]");
  await app.waitUntil(() => !!held().password);
  await app.type("id:network-password", "synthetic native password");
  await app.press("id:password-save");
  await app.waitUntil(() => held().password?.enabled && !held().pending);
  if (capture) await app.screenshot(".nsh/network-password.png");
  await app.press("role:button[Turn off]");
  await app.waitUntil(() => !held().password?.enabled && !held().pending);
  await app.press("id:network-page");
  await app.press("id:network-machine >> nth=0");
  await app.press("role:button[Local network]");
  await app.waitUntil(() => !!held().lan);
  await app.press("id:network-page");
  await app.press("id:network-machine >> nth=0");
  await app.press("role:button[HTTPS]");
  await app.waitUntil(() => !!held().https);
  await app.press("id:network-page");
  await app.press("role:button[Add a relay]");
  await app.waitUntil(() => !!held().relays && !held().pending);
  await app.press("id:pair-device-page");
  await app.waitUntil(() => !!held().invite && !held().pending);
  expect(held().invite.links.length > 0).toBe(true);
  if (capture) await app.screenshot(".nsh/pair-device-macos.png");
  await app.press("role:button[Add a machine]");
  await app.waitUntil(() => !!held().invite && !held().pending);
  const previous = held().invite.links.join(" ");
  await app.press("role:button[New invite]");
  await app.waitUntil(() => !held().pending && held().invite.links.join(" ") !== previous);
  if (capture) await app.screenshot(".nsh/add-machine-macos.png");
  await app.press("label:Settings");
  await app.press("role:button[Updates]");
  if (capture) await app.screenshot(".nsh/node-updates.png");
}, 60000);
