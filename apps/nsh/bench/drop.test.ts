import { expect, open, test } from "nsh/test";

for (const target of ["id:message:editor", "id:message-drop"]) {
  test(`dropping a local fixture on ${target} attaches its bytes to the draft`, async () => {
    const app = await open("../DraftProbe.tsx", {
      platform: "macos",
      width: 1000,
      height: 800,
    });
    await app.type("id:message:editor", "Synthetic drop");
    const path = new URL("./sample.txt", import.meta.url).pathname;
    await app.dropFiles(target, [`file://${path}`]);
    await app.wait(500);
    await app.keyboard.press("enter");
    await app.waitUntil(() => !!app.storage()["sent-message"]);
    expect(app.storage()["sent-files"]).toBe("[7]");
  });
}
