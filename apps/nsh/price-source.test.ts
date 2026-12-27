import { expect, open, test } from "nsh/test";

test("price source change sends an intent", async () => {
  const app = await open("./ViewGallery.tsx", { width: 390, height: 760 });
  await app.press("id:gallery-usage");
  await app.press("id:price-source");
  await app.press("Built in + models.dev");
  await app.waitUntil(() => !!app.storage()["fixture-price-source"]);
  expect(app.storage()["fixture-price-source"]).toBe("models.dev");
});
