import { expect, open, test } from "nsh/test";

test("split input and navigation retain the originating tab", async () => {
  const app = await open("./RemoteBrowserProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 760,
  });
  await app.waitUntil(() => app.storage()["remote-ready"] === "true");
  await app.press('id:browser-remote:["sample-a",0]');
  await app.waitUntil(() => app.storage()["remote-input"] === "sample-a");
  await app.press('id:browser-remote:["sample-b",1]');
  await app.waitUntil(() => app.storage()["remote-input"] === "sample-b");
  await app.press("id:browser-pane:sample-a");
  await app.press("id:browser-pane:sample-b >> role:button[Back]");
  await app.waitUntil(
    () => JSON.parse(app.storage()["remote-layout"] || "{}").tabs?.[1]?.index === 0,
  );
  expect(JSON.parse(app.storage()["remote-navigation"]).tab).toBe("sample-b");
  expect(JSON.parse(app.storage()["remote-navigation"]).action).toBe("back");
  await app.press("id:browser-pane:sample-b >> id:browser-address");
  await app.keyboard.press("mod+a");
  await app.keyboard.press("backspace");
  await app.type("id:browser-pane:sample-b >> id:browser-address", "status.example.com");
  await app.keyboard.press("enter");
  await app.waitUntil(
    () =>
      JSON.parse(app.storage()["remote-layout"] || "{}").tabs?.[1]?.pages?.[1]?.url ===
      "https://status.example.com/",
  );
  const value = JSON.parse(app.storage()["remote-layout"]);
  expect(value.tabs[0].pages[0].url).toBe("https://example.com/a");
  expect(value.tabs[1].index).toBe(1);
  expect(JSON.parse(app.storage()["remote-navigation"]).tab).toBe("sample-b");
  expect(JSON.parse(app.storage()["remote-navigation"]).action).toBe("address");
  await app.press("id:remote-new-tab");
  await app.press("id:browser-pane:sample-new >> id:browser-address");
  await app.type("id:browser-pane:sample-new >> id:browser-address", "new.example.com");
  await app.keyboard.press("enter");
  await app.waitUntil(() => {
    const tabs = JSON.parse(app.storage()["remote-layout"] || "{}").tabs;
    return (
      tabs?.find((tab: { id: string }) => tab.id === "sample-new")?.pages?.[1]?.url ===
      "https://new.example.com/"
    );
  });
  expect(JSON.parse(app.storage()["remote-navigation"]).tab).toBe("sample-new");
  expect(JSON.parse(app.storage()["remote-navigation"]).action).toBe("address");
});

test("uncertain browser action stays blocked and checks the original outcome", async () => {
  const app = await open("./RemoteBrowserProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 760,
  });
  await app.waitUntil(() => app.storage()["remote-ready"] === "true");
  await app.press("id:remote-uncertain");
  await app.press("id:browser-pane:sample-b >> role:button[Back]");
  await app.wait(100);
  expect(app.storage()["remote-navigation"]).toBeUndefined();
  await app.press("id:browser-check:sample-b");
  await app.waitUntil(() => app.storage()["remote-check"] === "sample-b");
});

test("missing browser installation uses the caller's action", async () => {
  const app = await open("./RemoteBrowserProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 760,
  });
  await app.waitUntil(() => app.storage()["remote-ready"] === "true");
  await app.press("id:remote-missing");
  await app.press("id:browser-install");
  await app.waitUntil(() => app.storage()["remote-install"] === "true");
});

test("console actions retain their tab identity", async () => {
  const app = await open("./RemoteBrowserProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 760,
  });
  await app.waitUntil(() => app.storage()["remote-ready"] === "true");
  await app.press("id:browser-pane:sample-b >> role:button[Console, 1 error]");
  await app.press("id:browser-pane:sample-b >> role:button[Ask agent]");
  await app.waitUntil(() => app.storage()["remote-ask"] === "sample-b:sample-error");
});

test("media permissions return selected devices or an explicit block", async () => {
  const app = await open("./RemoteBrowserProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 760,
  });
  await app.waitUntil(() => app.storage()["remote-ready"] === "true");
  await app.press("id:remote-media");
  await app.press("id:browser-media-audio");
  await app.press("Example microphone");
  await app.press("id:browser-media-video");
  await app.press("Example camera");
  await app.press("id:browser-media-allow");
  await app.waitUntil(() => !!app.storage()["remote-media-answer"]);
  const allowed = JSON.parse(app.storage()["remote-media-answer"]);
  expect(allowed.tab).toBe("sample-b");
  expect(allowed.choice.audio.id).toBe("sample-mic");
  expect(allowed.choice.video.id).toBe("sample-camera");
  await app.press("id:remote-media");
  await app.press("id:browser-media-audio");
  await app.press("A file…");
  await app.press("id:browser-media-allow");
  await app.waitUntil(
    () => JSON.parse(app.storage()["remote-media-answer"]).choice?.audio?.kind === "file",
  );
  expect(JSON.parse(app.storage()["remote-media-answer"]).choice.audio.id).toBe("sample-file");
  await app.press("id:remote-media");
  await app.press("id:browser-media-block");
  await app.waitUntil(() => JSON.parse(app.storage()["remote-media-answer"]).choice === null);
});
