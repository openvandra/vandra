import { open, test } from "nsh/test";

test("a known session party opens through the supplied callback", async () => {
  const app = await open("./ViewGallery.tsx", { platform: "macos", width: 960, height: 760 });
  await app.waitUntil(() => app.storage()["views-ready"] === "true");
  await app.press("id:gallery-envelope");
  await app.press("Open");
  await app.waitUntil(() => app.storage()["fixture-message-party-open"] === "true");
});
