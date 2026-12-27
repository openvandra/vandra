import { expect, open, test } from "nsh/test";

test("model selection submits provider and model separately", async () => {
  const app = await open("./ViewGallery.tsx", { width: 390, height: 760 });
  await app.press("id:gallery-agent");
  await app.press("id:agent-model-picker");
  // A phone lists where models come from first, as web's does.
  await app.press("role:button[Acme]");
  await app.press("another-model");
  await app.press("Done");
  await app.waitUntil(() => !!app.storage()["fixture-model"]);
  expect(JSON.parse(app.storage()["fixture-model"])).toEqual({
    provider: "acme",
    model: "another-model",
    effort: "",
  });
});
