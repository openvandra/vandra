import { expect, open, test } from "nsh/test";

const inner = {
  platform: "android" as const,
  width: 800,
  height: 902,
  modules: { nsh: { platform: { os: "android", idiom: "pad" } } },
};

for (const [state, action] of [
  ["idle", "Send"],
  ["running", "Stop"],
] as const) {
  test(`an unfolded Android screen keeps ${action} beside a long model name`, async () => {
    const app = await open("./CompactProbe.tsx", {
      ...inner,
      storage: { state, "model-name": "A long model name with provider and effort details" },
    });
    await app.waitFor("label:Options");
    const button = `role:button[${action}]`;
    await app.waitFor(button);
    const at = app.layout(button)!;
    const bar = app.layout("label:Options")!;
    expect(at.width).toBeGreaterThan(0);
    expect(at.x + at.width).toBeLessThanOrEqual(inner.width);
    expect(at.y + at.height).toBeLessThanOrEqual(inner.height);
    expect(at.x).toBeGreaterThanOrEqual(bar.x + bar.width);
    if (state === "running") {
      await app.press("label:Options");
      await app.waitFor("id:session-option-model");
      await app.back();
      await app.waitFor("id:session-option-model", { state: "gone" });
      await app.waitFor("label:Conversation actions");
      expect(app.storage()["opened-session"]).toBe(undefined);
    }
    await app.back();
    await app.waitFor("label:Conversation actions", { state: "gone" });
    await app.waitUntil(() => app.storage()["opened-session"] === "");
  });
}

test("an unfolded Android home gives titles and machine badges room", async () => {
  const app = await open("./HomeProbe.tsx", inner);
  await app.waitFor("id:conversation-row:first");
  const row = app.layout("id:conversation-row:first")!;
  const title = app.layout("text:Review the navigation")!;
  const machine = app.layout("text:Build")!;
  const status = app.layout("text:Offline")!;
  expect(row.height).toBeGreaterThan(32);
  expect(title.width).toBeGreaterThan(60);
  expect(title.x + title.width).toBeLessThanOrEqual(row.x + row.width + 1);
  expect(machine.x + machine.width).toBeLessThanOrEqual(status.x);
  expect(status.width).toBeGreaterThan(16);
});

for (const platform of ["android", "ios"] as const) {
  test(`${platform} keeps its own output layout for an image-only read`, async () => {
    const app = await open("./StreamingProbe.tsx", { platform, width: 440, height: 880 });
    await app.press("id:show-picture");
    await app.press("id:call");
    await app.waitFor("role:button[Load image]");
    expect(app.texts().includes("Tool input")).toBe(true);
    expect(app.count("id:tool-output")).toBe(platform === "android" ? 0 : 1);
    await app.press("role:button[Load image]");
    await app.waitUntil(() => app.storage()["requested-blob"] === "image/only");
  });
}

test("Android Enter adds a line and only Send submits the draft", async () => {
  const app = await open("./DraftProbe.tsx", inner);
  const editor = "id:message:editor";
  await app.type(editor, "First");
  await app.keyboard.press("enter");
  await app.type(editor, "Second");
  expect(app.value(editor)).toBe("First\nSecond");
  expect(app.storage().creations).toBe(undefined);
  await app.press("role:button[Send]");
  await app.waitUntil(() => !!app.storage()["sent-message"]);
  expect(app.storage()["sent-message"]).toBe("First\nSecond");
  expect(app.storage().creations).toBe("1");
});
