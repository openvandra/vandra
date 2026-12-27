import { expect, open, test } from "nsh/test";

test("device management submits rename, keep and confirmed revoke", async () => {
  const app = await open("./ViewGallery.tsx", { width: 390, height: 760 });
  await app.press("id:gallery-devices");
  await app.press("role:button[Check again]");
  await app.waitUntil(() => !!app.storage()["fixture-device-check"]);
  expect(app.storage()["fixture-device-check"]).toBe("sample-uncertain");
  await app.press("id:device-menu-sample-other");
  await app.press("id:device-rename-sample-other");
  await app.type("id:device-name", " two");
  await app.press("role:button[Rename]");
  await app.waitUntil(() => !!app.storage()["fixture-device-rename"]);
  expect(app.storage()["fixture-device-rename"]).toBe("sample-other:example two");
  await app.press("id:device-menu-sample-device");
  await app.press("id:device-keep-sample-device");
  await app.waitUntil(() => !!app.storage()["fixture-device-keep"]);
  expect(app.storage()["fixture-device-keep"]).toBe("sample-device");
  await app.press("id:device-menu-sample-other");
  await app.press("id:device-revoke-sample-other");
  await app.press("id:device-confirm-revoke");
  await app.waitUntil(() => !!app.storage()["fixture-device-revoke"]);
  expect(app.storage()["fixture-device-revoke"]).toBe("sample-other");
});
