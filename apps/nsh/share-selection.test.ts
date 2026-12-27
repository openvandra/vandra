import { expect, open, test } from "nsh/test";

test("range selection returns ordered message IDs", async () => {
  const app = await open("./ViewGallery.tsx", { platform: "macos", width: 960, height: 760 });
  await app.waitUntil(() => app.storage()["views-ready"] === "true");
  await app.press("id:gallery-share-selection");
  await app.press("id:share-select:user");
  await app.press("id:share-select:answer");
  await app.press("Share");
  await app.waitUntil(() => !!app.storage()["fixture-share-scope"]);
  expect(JSON.parse(app.storage()["fixture-share-scope"])).toEqual({
    kind: "range",
    ids: ["user", "answer"],
  });
});

test("from selection opens from the chosen user message", async () => {
  const app = await open("./ViewGallery.tsx", { platform: "macos", width: 960, height: 760 });
  await app.waitUntil(() => app.storage()["views-ready"] === "true");
  await app.press("id:gallery-share-selection");
  await app.press("id:share-mode");
  await app.press("From a message");
  await app.press("id:share-select:user");
  await app.press("Share");
  await app.waitUntil(() => !!app.storage()["fixture-share-scope"]);
  expect(JSON.parse(app.storage()["fixture-share-scope"])).toEqual({ kind: "from", id: "user" });
});
