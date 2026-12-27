import { expect, open, test } from "nsh/test";

test("activity opens person and conversation independently", async () => {
  const app = await open("./ViewGallery.tsx", { platform: "macos", width: 960, height: 760 });
  await app.waitUntil(() => app.storage()["views-ready"] === "true");
  await app.press("id:gallery-sharing");
  await app.press("id:sharing-activity");
  await app.press("id:activity-person:sample-event");
  await app.waitUntil(() => Boolean(app.storage()["fixture-activity-person"]));
  expect(app.storage()["fixture-activity-session"]).toBe(undefined);
  await app.press("id:activity-session:sample-event");
  await app.waitUntil(() => app.storage()["fixture-activity-session"] === "linux-box:sample");
});
