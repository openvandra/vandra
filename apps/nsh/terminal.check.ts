import { expect, open, test } from "nsh/test";

const capture = false;
test("workspace terminal sends input to the disposable Node and reattaches", async () => {
  const app = await open("../NodeProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1440,
    height: 900,
  });
  await app.setViewport(1440, 900);
  const state = () => JSON.parse(app.storage().client);
  await app.waitUntil(() => state().phase === "unpaired");
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  await app.keyboard.press("mod+shift+8");
  await app.waitUntil(() => !!state().selected);
  await app.press("id:terminal-panel");
  await app.press("role:button[New terminal]");
  await app.waitFor("role:button[Stop]");
  for (const key of "echo terminalok") await app.keyboard.press(key === " " ? "space" : key);
  await app.keyboard.press("enter");
  await app.waitUntil(() => app.texts().some((text) => text.trim() === "terminalok"));
  if (capture) {
    await app.press("role:button[Theme: system]");
    await app.screenshot(".nsh/terminal-light.png");
    await app.press("role:button[Theme: light]");
    await app.screenshot(".nsh/terminal-dark.png");
  }
  await app.press("id:terminal-panel");
  await app.press("id:terminal-panel");
  await app.press("role:button[Terminal 1]");
  await app.waitUntil(() => app.texts().some((text) => text.trim() === "terminalok"));
  for (const width of [800, 1440]) {
    await app.setViewport(width, 900);
    await app.waitFor("role:button[Terminal 1]");
    await app.press("role:button[Terminal 1]");
    await app.waitUntil(() => app.texts().some((text) => text.trim() === "terminalok"));
    if (width === 800) {
      for (const key of "echo compactok") await app.keyboard.press(key === " " ? "space" : key);
      await app.keyboard.press("enter");
      await app.waitUntil(() => app.texts().some((text) => text.trim() === "compactok"));
      if (capture) await app.screenshot(".nsh/terminal-compact-dark.png");
    } else {
      await app.waitUntil(() => app.texts().some((text) => text.trim() === "compactok"));
    }
  }
  await app.keyboard.press("mod+shift+9");
  await app.waitUntil(() => !state().connected);
  await app.waitUntil(() => state().connected, { timeout: 15000 });
  await app.press("role:button[Terminal 1]");
  await app.waitUntil(() => app.texts().some((text) => text.trim() === "terminalok"));
  for (const key of "exit") await app.keyboard.press(key);
  await app.keyboard.press("enter");
  await app.waitUntil(() => !app.accessibility("role:button[Stop]"));
  expect(app.texts().some((text) => text.trim() === "terminalok")).toBe(true);
}, 45000);
