import { expect, open, test } from "nsh/test";

test("pasting a Finder file URL attaches its bytes", async () => {
  const app = await open("../DraftProbe.tsx", { width: 1000, height: 800 });
  const editor = "id:message:editor";
  await app.type(editor, "Synthetic paste");
  const path = new URL("./sample.txt", import.meta.url).pathname;
  const fileURL = `file://${path}`;
  await app.paste(editor, { uris: [fileURL] });
  await app.wait(500);
  await app.keyboard.press("enter");
  await app.waitUntil(() => !!app.storage()["sent-message"]);
  expect(app.storage()["sent-files"]).toBe("[7]");
});
