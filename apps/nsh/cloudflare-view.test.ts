import { expect, open, test } from "nsh/test";
import { validCloudflareToken } from "./src/views/CloudflareConnect.tsx";

test("managed relay tokens are bounded", () => {
  expect(validCloudflareToken(" ")).toBe(false);
  expect(validCloudflareToken("x".repeat(4096))).toBe(true);
  expect(validCloudflareToken("x".repeat(4097))).toBe(false);
});

test("managed relay setup passes only the selected account after token entry", async () => {
  const app = await open("./ViewGallery.tsx", { platform: "macos", width: 960, height: 760 });
  await app.waitUntil(() => app.storage()["views-ready"] === "true");
  await app.press("id:gallery-cloudflare");
  await app.type("id:cloudflare-token", "synthetic-token");
  await app.press("id:cloudflare-account");
  await app.press("acme");
  await app.press("Connect");
  await app.waitUntil(() => app.storage()["fixture-cloudflare-account"] === "example-one");
});

test("managed relay delete sends the explicit worker choice", async () => {
  const app = await open("./ViewGallery.tsx", { platform: "macos", width: 960, height: 760 });
  await app.waitUntil(() => app.storage()["views-ready"] === "true");
  await app.press("id:gallery-worker");
  await app.press("id:relay-worker-menu");
  await app.press("Remove and delete Worker");
  await app.waitUntil(() => app.storage()["fixture-worker-delete"] === "true");
});

test("managed relay setup can open when manual relay editing is unavailable", async () => {
  const app = await open("./ViewGallery.tsx", { platform: "macos", width: 960, height: 760 });
  await app.waitUntil(() => app.storage()["views-ready"] === "true");
  await app.press("id:gallery-relay-launch");
  await app.press("id:relay-cloudflare");
  await app.waitUntil(() => app.storage()["fixture-relay-launch"] === "true");
});
