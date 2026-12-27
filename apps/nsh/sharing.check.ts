import { expect, open, test } from "nsh/test";

const capture = false;
test("a share link is issued and revoked by the synthetic Node", async () => {
  const app = await open("../NodeProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1100,
    height: 900,
  });
  const state = () => JSON.parse(app.storage().client);
  const shares = () => JSON.parse(app.storage().sharing).shares;
  await app.waitUntil(() => state().phase === "unpaired");
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  await app.keyboard.press("mod+shift+8");
  await app.waitUntil(() => !!state().selected);
  await app.type("id:message:editor", "say Shared synthetic response");
  await app.press("id:message:submit");
  await app.waitUntil(
    () =>
      state().sessions[0].state === 1 &&
      state().items.some((item: { text: string }) => item.text === "Shared synthetic response"),
  );
  await app.press("label:Conversation actions");
  await app.press("Share");
  await app.press("role:button[Create link]");
  await app.press("role:dialog >> label:Copy");
  expect(app.clipboard()?.includes("#/share/")).toBe(true);
  if (capture) await app.screenshot(".nsh/share-created.png");
  await app.press("role:dialog >> label:Close");
  await app.press("role:button[Sharing]");
  await app.waitUntil(() => shares().length === 1);
  await app.press("role:button[Shared by me]");
  if (capture) await app.screenshot(".nsh/sharing-by-me.png");
  await app.press("role:button[Revoke]");
  await app.waitUntil(() => shares()[0].state === 3);
  expect(shares()).toHaveLength(1);
}, 30000);
