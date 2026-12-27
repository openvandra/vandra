import { expect, open, test } from "nsh/test";

test("relay code is normalized before password pairing", async () => {
  const app = await open("./ViewGallery.tsx", { platform: "macos", width: 960, height: 760 });
  await app.waitUntil(() => app.storage()["views-ready"] === "true");
  await app.press("id:gallery-relay-code");
  await app.type("id:relay-code", "abcd-2345");
  await app.press("id:relay-connect");
  await app.waitUntil(() => !!app.storage()["fixture-relay-code"]);
  expect(app.storage()["fixture-relay-code"]).toBe("ABCD2345");
  await app.type("id:relay-password", "example-password");
  await app.press("id:relay-connect");
  await app.waitUntil(() => app.storage()["fixture-relay-paired"] === "true");
});
