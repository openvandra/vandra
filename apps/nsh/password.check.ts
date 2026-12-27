import { expect, open, test } from "nsh/test";
import fixture from "./node.json";

const capture = false;
test("a password-only Node refuses a wrong password and pairs without approval", async () => {
  const app = await open("../NodeProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1100,
    height: 760,
  });
  const state = () => JSON.parse(app.storage().client);
  await app.waitUntil(() => state().phase === "unpaired");
  await app.press("id:pair-link");
  await app.keyboard.press("mod+a");
  await app.type("id:pair-link", new URL(fixture.invite).origin);
  await app.press("id:pair");
  await app.type("id:pair-password", "wrong-synthetic-password");
  await app.press("id:pair");
  await app.waitUntil(() => state().phase === "unpaired" && !!state().error, { timeout: 15000 });
  expect(state().connected).toBe(false);
  expect(JSON.stringify(app.storage()).includes("wrong-synthetic-password")).toBe(false);
  if (capture) await app.screenshot(".nsh/password-refused.png");
  await app.type("id:pair-password", "synthetic-password");
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  expect(state().code ?? "").toBe("");
  if (capture) await app.screenshot(".nsh/password-paired.png");
}, 30000);
