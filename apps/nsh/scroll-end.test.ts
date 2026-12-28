import { expect, open, test } from "nsh/test";

test("scroll-to-end button appears when scrolled up, jumps to end, and hides", async () => {
  const app = await open("./ScrollEndProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 760,
  });
  await app.waitFor("id:transcript");
  await app.wait(250);

  // Initially at the end: button is hidden and not pressable.
  expect(app.count("role:button[Scroll to end]")).toBe(0);

  // Scroll up away from the end: button appears inside transcript, above composer dock.
  await app.scroll("id:transcript", -800);
  await app.waitFor("role:button[Scroll to end]");
  await app.wait(200);
  expect(app.viewStyle("role:button[Scroll to end]")!.opacity).toBe(1);

  const button = app.layout("role:button[Scroll to end]")!;
  const scroller = app.layout("id:transcript")!;
  const dock = app.layout("id:composer-dock")!;
  expect(button.y + button.height).toBeLessThanOrEqual(scroller.y + scroller.height + 1);
  expect(button.y + button.height).toBeLessThanOrEqual(dock.y + 1);

  // Press the button: scrolls back to the end and disappears.
  await app.press("role:button[Scroll to end]");
  await app.waitUntil(() => app.count("role:button[Scroll to end]") === 0, { timeout: 5000 });
  await app.waitUntil(() => app.texts().includes("at-end"), { timeout: 5000 });
});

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

test("scroll-to-end button stays centered and above dock at narrow macOS width", async () => {
  const app = await open("./ScrollEndProbe.tsx", {
    platform: "macos",
    width: 640,
    height: 720,
  });
  await app.waitFor("id:transcript");
  await app.wait(250);
  expect(app.count("role:button[Scroll to end]")).toBe(0);

  await app.scroll("id:transcript", -800);
  await app.waitFor("role:button[Scroll to end]");
  const button = app.layout("role:button[Scroll to end]")!;
  const scroller = app.layout("id:transcript")!;
  const dock = app.layout("id:composer-dock")!;
  const scrollerCenter = scroller.x + scroller.width / 2;
  const buttonCenter = button.x + button.width / 2;
  expect(Math.abs(buttonCenter - scrollerCenter)).toBeLessThanOrEqual(2);
  expect(button.y + button.height).toBeLessThanOrEqual(dock.y + 1);

  await app.press("role:button[Scroll to end]");
  await app.waitUntil(() => app.count("role:button[Scroll to end]") === 0, { timeout: 5000 });
});
