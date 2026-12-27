import { expect, open, test } from "nsh/test";

const capture = false;
test("browser recovery, install, console and media use a fake Node", async () => {
  const app = await open("./BrowserToolsProbe.tsx", {
    platform: "macos",
    width: 1100,
    height: 900,
  });
  const state = () => JSON.parse(app.storage()["browser-state"] || "{}");
  await app.waitUntil(() => !!state().installation && !state().installing);
  await app.press("id:browser-install");
  await app.waitUntil(() => state().installation?.name === "Synthetic browser");
  await app.type("id:browser-address", "http://127.0.0.1:18080/first");
  await app.keyboard.press("enter");
  await app.waitUntil(() => state().uncertain?.length === 1);
  if (capture) await app.screenshot(".nsh/browser-uncertain.png");
  await app.press("role:button[Use current Node tabs]");
  await app.waitUntil(() => state().active === "tab-1" && !!state().media);
  expect(state().tabs.length).toBe(1);
  await app.press("id:browser-media-audio");
  await app.press("A file…");
  await app.press("id:browser-media-allow");
  await app.waitUntil(() => app.storage()["media-answer"] === "2");
  expect(app.storage()["media-file"]).toBe("320");
  await app.press("id:browser-media-allow");
  await app.waitUntil(
    () => app.storage()["microphone-frame"] === "2" && app.storage()["camera-frame"] === "14",
  );
  await app.press("label:Console");
  await app.waitUntil(() => state().tabs[0].console?.[0]?.text === "Synthetic console message");
  if (capture) await app.screenshot(".nsh/browser-tools.png");
});
