import { expect, open, test } from "nsh/test";

const capture = false;
test("a managing guest changes only Node-confirmed conversation settings", async () => {
  const app = await open("../GuestProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1100,
    height: 760,
  });
  const state = () => JSON.parse(app.storage().client);
  const guest = () => JSON.parse(app.storage().guest || "{}");
  await app.waitUntil(() => !!app.storage()["share-link"] || !!app.storage()["setup-error"], {
    timeout: 20000,
  });
  expect(app.storage()["setup-error"]).toBeUndefined();
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  await app.press("role:button[Sharing]");
  await app.press("role:button[Shared with me]");
  await app.press("role:button[Share link]");
  await app.paste("label:Share link", { text: app.storage()["share-link"] });
  await app.press("role:button[Open]");
  await app.press("role:button[Open] >> nth=1");
  await app.waitUntil(() => app.storage()["incoming-shares"] === "1", { timeout: 15000 });
  await app.press("Synthetic shared conversation");
  await app.waitUntil(() => guest().items?.includes("Synthetic shared history"), {
    timeout: 15000,
  });
  await app.waitUntil(() => guest().state === "connected");
  await app.press("role:button[More]");
  await app.press("Rename");
  await app.type("id:guest-title", " ");
  await app.keyboard.press("mod+a");
  await app.paste("id:guest-title", { text: "Renamed shared conversation" });
  await app.keyboard.press("mod+shift+u");
  await app.press("Save");
  await app.waitUntil(() => guest().commands.manage?.phase === "uncertain");
  await app.press("role:button[Check again]");
  await app.waitUntil(() => guest().commands.manage?.phase === "accepted");
  await app.waitUntil(() => guest().title === "Renamed shared conversation");
  await app.press("Ask");
  await app.press("Full access");
  await app.waitUntil(() => guest().permission === "full");
  await app.press("Default · Sonnet · Medium");
  await app.press("Opus");
  await app.waitUntil(() => guest().model === "claude-opus-5-5");
  if (capture) await app.screenshot(".nsh/guest-management.png");
  await app.press("role:button[More]");
  await app.press("Compact conversation");
  await app.waitUntil(() => guest().compactions === 1 && !guest().running);

  await app.press("role:button[More]");
  await app.press("Archive");
  await app.waitUntil(() => guest().commands.manage?.phase === "accepted" && guest().archived);
}, 30000);
