import { open, test } from "nsh/test";

test("update controls invoke only their supplied callbacks", async () => {
  const app = await open("./ViewGallery.tsx", { platform: "macos", width: 960, height: 760 });
  await app.waitUntil(() => app.storage()["views-ready"] === "true");
  await app.press("id:gallery-updates");
  await app.press("role:button[Update Vandra and agents · 1]");
  await app.waitUntil(() => app.storage()["fixture-update-all"] === "true");
  await app.press("id:app-update-install");
  await app.waitUntil(() => app.storage()["fixture-app-update"] === "true");
});
