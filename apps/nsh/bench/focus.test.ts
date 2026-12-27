import { expect, open, test } from "nsh/test";

test("keyboard submission targets the focused project after switching", async () => {
  const app = await open("../LargeNetworkProbe.tsx", { width: 1100, height: 760 });
  await app.press("id:probe-first");
  await app.type("id:message:editor", "first draft");
  await app.press("id:probe-second");
  await app.type("id:message:editor", "second draft");
  await app.keyboard.press("enter");
  await app.waitUntil(() => !!app.storage().submission);
  expect(app.storage().submission).toBe("node-0-s31:second draft");
  expect(app.storage()["submission-origin"]).toBe("node-0/node-0-s31");
  await app.press("id:probe-first");
  // What was written here before is there still.
  await app.waitFor("first draft");
  // The focus alone puts the caret at its end.
  await app.type("id:message:editor", "");
  await app.type("id:message:editor", " again");
  await app.keyboard.press("enter");
  await app.waitUntil(() => app.storage().submission?.startsWith("node-0-s30:") ?? false);
  expect(app.storage().submission).toBe("node-0-s30:first draft again");
  expect(app.storage()["submission-origin"]).toBe("node-0/node-0-s30");
});
