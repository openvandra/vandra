import { expect, open, test } from "nsh/test";

test("a saved owned Network requires an explicit start", async () => {
  const app = await open("./ManagedStartupProbe.tsx");
  const state = () => JSON.parse(app.storage().startup || "{}");
  await app.waitUntil(() => state().exists && !state().busy);
  expect(app.storage().starts).toBeUndefined();
  expect(state().owned).toBe(false);
  await app.press("Start saved Network");
  await app.waitUntil(() => state().owned);
  expect(app.storage().starts).toBe("1");
});
