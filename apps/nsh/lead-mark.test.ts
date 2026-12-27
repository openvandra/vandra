import { open, test } from "nsh/test";

test("the model picker's mark follows the agent", async () => {
  const app = await open("./LeadMarkProbe.tsx", { platform: "macos", width: 800, height: 600 });
  await app.waitFor("id:agent-model-picker");
  await app.press("id:arrive");
  await app.waitFor("id:lead-mark:one");
  await app.press("id:switch");
  await app.waitFor("id:lead-mark:two");
  await app.waitFor("id:lead-mark:one", { state: "gone" });
  await app.press("id:leave");
  await app.waitFor("id:lead-mark:two", { state: "gone" });
});
