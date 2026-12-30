import { expect, open, test } from "nsh/test";

test("images demo exposes folded ACP file_show pair, single image, loading, failure retry, user photo, and video note", async () => {
  const app = await open("./ViewGallery.tsx", {
    platform: "macos",
    width: 960,
    height: 1100,
  });
  await app.waitUntil(() => app.storage()["views-ready"] === "true");
  await app.press("id:gallery-images");

  // Wait for the folded turn's final answer and its two ACP file_show images
  // to appear directly outside the folded "Worked" activity.
  await app.waitFor("role:button[before.png]");
  expect(app.count("role:button[before.png]")).toBe(1);
  expect(app.count("role:button[after.png]")).toBe(1);
  expect(app.count("role:button[overview.png]")).toBe(1);

  // User-sent photo renders in the user bubble, and a failed user-sent photo
  // exposes its failure reason visibly to the reader.
  expect(app.count("id:attachment-image")).toBeGreaterThanOrEqual(1);

  // Failed image shows its localized reason and recovers when Retry is pressed.
  const textsBefore = app.texts().join("\n");
  expect(textsBefore).toContain("Image exceeds 4 MB preview limit");
  expect(textsBefore).toContain("Image load timed out");
  expect(textsBefore).toContain("Inline video playback is not supported");
  expect(app.count("role:button[Download walkthrough.mp4]")).toBe(1);

  await app.press("role:button[Retry · broken-shot.png]");
  await app.waitUntil(() => app.storage()["fixture-images-retry"] === "image/demo/failed");
  await app.waitFor("role:button[broken-shot.png]");
}, 60000);
