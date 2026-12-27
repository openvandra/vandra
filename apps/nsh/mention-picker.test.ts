import { expect, open, test } from "nsh/test";

const capture = false;
test("mention picker inserts a start intent and references another fake Node", async () => {
  const app = await open("./MentionPickerProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 760,
  });
  await app.type("id:message:editor", "@New");
  await app.press("New conversation");
  await app.press("role:button[Insert mention]");
  await app.press("id:message:submit");
  await app.waitUntil(() => (app.storage().sent || "").includes("<vandra-start"));
  expect(app.storage().sent).toContain('provider="own"');
  await app.type("id:message:editor", "@Other");
  await app.press("Other Node conversation");
  if (capture) await app.screenshot(".nsh/mention-other-node.png");
  await app.press("id:message:submit");
  await app.waitUntil(() => (app.storage().sent || "").includes("other-session"));
  expect(app.storage().sent).toContain('node="Synthetic other Node"');
});
