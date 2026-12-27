import { expect, open, test } from "nsh/test";

test("changing the default agent preserves existing model settings", async () => {
  const app = await open("./ViewGallery.tsx", { width: 390, height: 760 });
  await app.press("id:gallery-defaults");
  await app.press("id:defaults-agent");
  await app.press("role:option[Sample agent]");
  await app.waitUntil(() => !!app.storage()["fixture-defaults"]);
  const result = JSON.parse(app.storage()["fixture-defaults"]);
  expect(result.agent).toBe("sample");
  expect(result.agents[0].model.provider).toBe("acme");
  expect(result.agents[0].effort).toBe("high");
});
