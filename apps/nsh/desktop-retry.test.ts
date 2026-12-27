import { expect, open, test } from "nsh/test";

test("the blocked desktop can retry without closing its window", async () => {
  const app = await open("./DesktopStartProbe.tsx", {
    platform: "macos",
    width: 1100,
    height: 760,
  });
  await app.waitFor("id:retry-open");
  expect(app.texts().some((text) => text.includes("already running"))).toBe(true);
  expect(app.count("id:pair-link")).toBe(0);
  expect(app.count("id:start-network")).toBe(0);
  await app.press("id:retry-open");
  await app.waitFor("id:pair-link");
  expect(app.count("id:retry-open")).toBe(0);
});
