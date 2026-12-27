import { expect, open, test } from "nsh/test";

const probe = () => open("./DraftProbe.tsx", { platform: "macos", width: 1000, height: 800 });
const editor = "id:message:editor";

test("mod+n leaves a conversation for a new one, and keeps the draft begun there", async () => {
  const app = await probe();
  await app.press("id:sidebar-row:first >> role:button >> nth=0");
  await app.waitUntil(() => app.storage()["opened-session"] === "first");
  await app.keyboard.press("mod+n");
  await app.waitUntil(() => app.storage()["opened-session"] === "");
  await app.type(editor, "Synthetic draft");
  await app.keyboard.press("mod+n");
  await app.keyboard.press("enter");
  await app.waitUntil(() => !!app.storage()["sent-message"]);
  expect(app.storage()["sent-message"]).toBe("Synthetic draft");
});

test("mod+n does nothing behind the search", async () => {
  const app = await probe();
  await app.press("id:sidebar-row:first >> role:button >> nth=0");
  await app.waitUntil(() => app.storage()["opened-session"] === "first");
  await app.keyboard.press("mod+k");
  await app.wait(300);
  await app.keyboard.press("mod+n");
  await app.wait(300);
  expect(app.storage()["opened-session"]).toBe("first");
});
