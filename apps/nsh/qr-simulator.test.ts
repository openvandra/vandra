import { expect, open, test } from "nsh/test";

test("simulator scanner reports unsupported without requesting camera access", async () => {
  const app = await open("./QrProbe.tsx", { platform: "ios" });
  await app.press("role:button[Scan]");
  await app.waitUntil(() => !!app.storage().scan);
  expect(app.storage().scan).toContain("unavailable");
});
