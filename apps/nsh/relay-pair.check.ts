import { expect, open, test } from "nsh/test";
import fixture from "./node.json";

const capture = false;
test("relay code pairs through the selected synthetic relay with password rejection", async () => {
  const app = await open("../RelayPairProbe.tsx", {
    platform: "macos",
    network: "live",
    width: 1100,
    height: 760,
  });
  const state = () => JSON.parse(app.storage().joining || "{}");
  try {
    await app.waitUntil(() => !!app.storage()["reach-code"], { timeout: 15000 });
  } catch (error) {
    throw new Error(`${error}: ${app.storage()["owner-error"] ?? "No relay code received"}`);
  }
  await app.press("id:more-ways");
  await app.press("label:Join with a relay code");
  await app.type("id:pair-relay", fixture.relay);
  await app.type("id:relay-code", app.storage()["reach-code"]);
  await app.press("id:relay-connect");
  await app.type("id:relay-password", "wrong-synthetic-password");
  await app.press("id:relay-connect");
  await app.waitUntil(() => state().phase === "unpaired" && !!state().error, { timeout: 15000 });
  expect(state().connected).toBe(false);
  if (capture) await app.screenshot(".nsh/relay-code-refused.png");
  await app.type("id:relay-password", "synthetic-password");
  await app.press("id:relay-connect");
  await app.waitUntil(() => state().connected && state().agents > 0, { timeout: 15000 });
  expect(JSON.stringify(app.storage()).includes("synthetic-password")).toBe(false);
  if (capture) await app.screenshot(".nsh/relay-code-paired.png");
}, 60000);
