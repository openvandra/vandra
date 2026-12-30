import { expect, open, test } from "nsh/test";

const button = "id:a2ui:east:submit";
const field = "id:a2ui:east:note";
async function start(role: string, locale = "en") {
  const app = await open("./GuestCardsProbe.tsx", {
    platform: "macos",
    width: 940,
    height: 940,
    storage: { role, locale },
  });
  await app.waitFor(button);
  await app.waitFor(field);
  return app;
}
for (const [role, locale, hint] of [
  ["anonymous", "en", "Reply by typing a message."],
  ["signed", "zh-Hans", "请打字回复。"],
  ["manage", "ja", "メッセージを入力して返信してください。"],
  ["view", "ko", "메시지를 입력해 답장하세요."],
] as const) {
  test(`Shared card controls report disabled to accessibility (${role})`, async () => {
    const app = await start(role, locale);
    for (const id of [field, button]) {
      expect(app.enabled(id)).toBe(false);
      expect(app.accessibility(id)?.disabled).toBe(true);
    }
    expect(app.texts()).toContain(hint);
    if (role === "view") {
      expect(app.texts()).toContain("Answered");
      return;
    }
    await app.type("id:message:editor", "A manual reply");
    await app.press("id:message:submit");
    await app.waitUntil(() => app.storage().sent === "A manual reply");
  });
}
test("A stale card action cannot use a guest's ordinary send path", async () => {
  const app = await start("manage");
  await app.press("id:attempt");
  await app.waitUntil(() => Boolean(app.storage().attempt));
  expect(app.storage().attempt).toContain("read-only");
  expect(app.storage().sent).toBeUndefined();
});
