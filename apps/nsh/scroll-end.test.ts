import { expect, open, test } from "nsh/test";

test("streaming updates do not yank scroll back while scrolled up, and resume following after click", async () => {
  const app = await open("./ScrollEndProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 760,
  });
  await app.waitFor("id:transcript");
  await app.wait(250);

  await app.scroll("id:transcript", -900);
  await app.waitFor("role:button[Scroll to end]");
  await app.waitUntil(() => app.texts().includes("scrolled-up"), { timeout: 5000 });

  // Stream live updates and append a new turn while scrolled up: must stay scrolled up.
  await app.press("id:stream-chunk");
  await app.press("id:stream-chunk");
  await app.press("id:append-turn");
  await app.wait(300);
  expect(app.count("role:button[Scroll to end]")).toBe(1);
  expect(app.texts().includes("scrolled-up")).toBe(true);

  // Click scroll-to-end: returns to latest message, hides button, and resumes following new chunks.
  await app.press("role:button[Scroll to end]");
  await app.waitUntil(() => app.count("role:button[Scroll to end]") === 0, { timeout: 5000 });
  await app.waitUntil(() => app.texts().includes("at-end"), { timeout: 5000 });

  await app.press("id:stream-chunk");
  await app.press("id:append-turn");
  await app.wait(300);
  expect(app.count("role:button[Scroll to end]")).toBe(0);
  expect(app.texts().includes("at-end")).toBe(true);
});
