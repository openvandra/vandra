import { BrowserQuality } from "@vandra/app";
import { expect, open, test } from "nsh/test";

const capture = false;

test("browser address drafts and navigation reach the fake Node facade", async () => {
  const app = await open("./BrowserClientProbe.tsx", {
    platform: "macos",
    width: 1100,
    height: 760,
  });
  const state = () => JSON.parse(app.storage()["browser-state"] || "{}");
  await app.waitUntil(() => state().active === "draft:1");
  await app.type("id:browser-address", "http://127.0.0.1:18080/first");
  await app.keyboard.press("enter");
  await app.waitUntil(() => state().tabs?.[0]?.pages?.[0]?.url.endsWith("/first"));
  await app.type("id:browser-address", " ");
  await app.keyboard.press("mod+a");
  await app.keyboard.press("backspace");
  await app.type("id:browser-address", "http://127.0.0.1:18080/second");
  await app.keyboard.press("enter");
  await app.waitUntil(() => state().tabs[0]?.pages[state().tabs[0].index]?.url.endsWith("/second"));
  expect(JSON.parse(app.storage()["browser-intent"]).kind.case).toBe("navigate");
  await app.press("role:button[Back]");
  await app.waitUntil(() => state().tabs[0]?.pages[state().tabs[0].index]?.url.endsWith("/first"));
  expect(JSON.parse(app.storage()["browser-intent"]).kind).toEqual({ case: "go", value: -1 });
  await app.waitUntil(() => !!state().tabs[0]?.remote?.frame?.src);
  expect(app.storage()["browser-quality"]).toBe(String(BrowserQuality.AUTO));
  await app.keyboard.press("mod+shift+q");
  await app.waitUntil(() => app.storage()["browser-quality"] === String(BrowserQuality.SAVE_DATA));
  if (capture) {
    await app.press('id:browser-remote:["draft:1",0]');
    await app.waitUntil(() => app.storage()["browser-input"] === "pointer");
    await app.screenshot(".nsh/browser-client.png");
  }
});
