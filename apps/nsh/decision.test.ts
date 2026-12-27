import { expect, open, test } from "nsh/test";
import { COMMAND_TIMEOUT_MS } from "./src/client/timeout.ts";

test("an outstanding review blocks refusal and its card checks the same request", async () => {
  const app = await open("./DecisionProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 900,
    clock: {},
  });
  await app.waitFor("role:button[Allow]");
  await app.press("role:button[Allow]");
  await app.waitUntil(() => app.storage().review === "pending");
  await expect(app.press("role:button[Refuse]")).rejects.toThrow("is disabled");
  await app.clock!.runFor(COMMAND_TIMEOUT_MS + 1);
  await app.waitUntil(() => app.storage().review === "uncertain");
  await app.press("id:refuse");
  await app.press("role:button[Check again]");
  await app.waitUntil(() => app.storage().review === "rejected");
  await app.press("role:button[Refuse]");
  await app.waitUntil(() => app.storage().review === "pending");
});

test("the pairing request locks both answers while permission is pending", async () => {
  const app = await open("./DecisionProbe.tsx", { platform: "macos", width: 960, height: 960 });
  await app.press("id:pair");
  await app.waitFor("role:button[Deny]");
  await app.press("role:button[Deny]");
  await expect(app.press("role:button[Allow]")).rejects.toThrow("is disabled");
});
