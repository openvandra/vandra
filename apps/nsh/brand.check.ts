import { expect, open, test } from "nsh/test";

const capture = false;
for (const reducedMotion of [false, true]) {
  test(`brand motion preference: ${reducedMotion ? "reduced" : "full"}`, async () => {
    const app = await open("../BrandGallery.tsx", {
      platform: "macos",
      width: 1080,
      height: 860,
      reducedMotion,
    });
    await app.waitUntil(() => app.storage()["brand-ready"] === "true");
    if (reducedMotion) {
      const state = JSON.parse(app.storage()["brand-motion"]);
      expect(state.x).toBe(80);
      expect(state.elapsed < 1000).toBe(true);
      expect(state.takes).toEqual([1, 0, 0]);
    }
    if (capture) {
      await app.wait(1200);
      await app.screenshot(`.nsh/brand-${reducedMotion ? "reduced" : "full"}.png`);
      await app.press("id:appearance");
      await app.press("id:step");
      await app.screenshot(`.nsh/brand-${reducedMotion ? "reduced" : "full"}-dark.png`);
    }
  });
}
