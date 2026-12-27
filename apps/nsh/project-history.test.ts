import { expect, open, test } from "nsh/test";

test("project history forks the selected agent record", async () => {
  const app = await open("./ViewGallery.tsx", { platform: "macos", width: 960, height: 900 });
  await app.waitUntil(() => app.storage()["views-ready"] === "true");
  await app.press("id:gallery-project");
  await app.press("Fork");
  await app.waitUntil(() => app.storage()["fixture-past-fork"] === "past-example");
  expect(app.storage()["fixture-past-view"]).toBeUndefined();
});

test("project mention search opens the selected result", async () => {
  const app = await open("./ViewGallery.tsx", { platform: "macos", width: 960, height: 900 });
  await app.waitUntil(() => app.storage()["views-ready"] === "true");
  await app.press("id:gallery-project");
  await app.type("id:project-search", "mention");
  await app.press("Example mention");
  await app.waitUntil(() => app.storage()["fixture-project-mention"] === "mention-example");
});

test("network search opens the selected Node result", async () => {
  const app = await open("./ViewGallery.tsx", { platform: "macos", width: 960, height: 760 });
  await app.waitUntil(() => app.storage()["views-ready"] === "true");
  await app.press("id:gallery-search");
  await app.type("id:search-query", "sample");
  await app.press("Example conversation");
  await app.waitUntil(() => app.storage()["fixture-search-result"] === "example-hit");
});
