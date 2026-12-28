import { expect, open, test } from "nsh/test";

test("the guest reader follows a disjoint replacement even in the same epoch", async () => {
  const app = await open("./HistoryFillProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 760,
    storage: { scenario: "guest-reset" },
  });
  await app.waitFor("id:transcript:message:initial-a-29");
  await app.wait(200);
  await app.scroll("id:transcript", -900);
  await app.waitFor("role:button[Scroll to end]");
  await app.wait(150);
  await app.press("id:release-hold");
  await app.wait(500);
  expect(app.count("id:transcript:message:replacement-a-34")).toBe(1);
  expect(app.count("role:button[Scroll to end]")).toBe(0);
});
