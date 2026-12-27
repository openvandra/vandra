import { open, test } from "nsh/test";

test("editing a user message remains interactive after transcript updates", async () => {
  const app = await open("./UserMessageProbe.tsx", { width: 960, height: 760 });
  await app.press("Update");
  await app.press("role:button[Edit from here]");
  await app.waitUntil(() => app.storage()["fixture-edited"] === "example-user");
});
