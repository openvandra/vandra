import { open, test } from "nsh/test";

test("outgoing share revoke reaches the caller at desktop and phone widths", async () => {
  for (const width of [390, 960]) {
    const app = await open("./ViewGallery.tsx", { platform: "macos", width, height: 760 });
    await app.waitUntil(() => app.storage()["views-ready"] === "true");
    await app.press("id:gallery-sharing");
    await app.press("id:sharing-by-me");
    await app.press("role:button[Revoke]");
    await app.waitUntil(() => app.storage()["fixture-revoke-share"] === "linux-box");
  }
});
