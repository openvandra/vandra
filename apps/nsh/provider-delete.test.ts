import { expect, open, test } from "nsh/test";

test("confirmed provider deletion calls the supplied intent", async () => {
  const app = await open("./ViewGallery.tsx", { platform: "macos", width: 960, height: 760 });
  await app.waitUntil(() => app.storage()["views-ready"] === "true");
  await app.press("id:gallery-provider-delete");
  await app.press("role:button[Delete]");
  await app.press("id:provider-confirm-delete");
  await app.waitUntil(() => !!app.storage()["fixture-provider-delete"]);
  expect(app.storage()["fixture-provider-delete"]).toBe("example");
});
