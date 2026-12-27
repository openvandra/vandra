import { expect, open, test } from "nsh/test";

test("file identity survives reopening and rejects corrupt or oversized records", async () => {
  const app = await open("../../FileIdentityProbe.tsx");
  await app.waitUntil(() => !!app.storage()["identity-cleaned"], { timeout: 15000 });
  expect(app.storage()).toEqual({ "identity-result": "pass", "identity-cleaned": "true" });
});
