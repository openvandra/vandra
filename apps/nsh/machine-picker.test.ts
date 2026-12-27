import { expect, open, test } from "nsh/test";

test("selecting another connected machine reports its key", async () => {
  const app = await open("./ViewGallery.tsx", { width: 390, height: 760 });
  await app.press("id:gallery-new");
  await app.press("id:machine-picker");
  await app.press("example");
  await app.waitUntil(() => !!app.storage()["fixture-machine"]);
  expect(app.storage()["fixture-machine"]).toBe("example");
});
