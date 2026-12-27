import { expect, open, test } from "nsh/test";

test("deferred image requests remain interactive after a turn update", async () => {
  const app = await open("./MediaProbe.tsx", { width: 390, height: 760 });
  await app.press("Update turn");
  await app.press("id:call");
  await app.press("role:button[Load image]");
  await app.waitUntil(() => !!app.storage()["requested-blob"]);
  expect(app.storage()["requested-blob"]).toBe("image/example");
});

test("tool output image remains interactive after a turn update", async () => {
  const app = await open("./MediaProbe.tsx", { width: 390, height: 760 });
  await app.press("Use screenshot");
  await app.press("Update turn");
  await app.press("role:button[Load image]");
  await app.waitUntil(() => !!app.storage()["requested-blob"]);
  expect(app.storage()["requested-blob"]).toBe("image/example");
});
