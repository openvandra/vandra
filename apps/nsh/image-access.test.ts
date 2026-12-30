import { expect, open, test } from "nsh/test";

const viewer = "id:media-viewer-image";
async function start(shared: boolean, local = false) {
  const app = await open("./ImageAccessProbe.tsx", {
    platform: "macos",
    width: 1560,
    height: 920,
  });
  await app.waitFor("id:attachment-image");
  if (local) {
    await app.press("id:local-preview");
    await app.wait(200);
  }
  if (shared) {
    await app.press("role:button[Sharing]");
    await app.press("With me");
    await app.press("Shared build");
    await app.waitFor("role:button[Back to sharing]");
    await app.waitFor("id:attachment-image");
  }
  await app.press("role:button[Image]");
  await app.waitFor(viewer);
  return app;
}

for (const event of ["deny", "delete", "deny local preview"]) {
  test(`open image survives disconnect but closes on ${event} with selected unchanged`, async () => {
    const app = await start(false, event === "deny local preview");
    await app.press("id:offline");
    await app.wait(250);
    expect(app.count(viewer)).toBe(1);
    await app.press(event === "delete" ? "id:delete" : "id:deny");
    await app.waitUntil(() => app.count("id:attachment-image") === 0);
    await app.wait(250);
    expect(app.count(viewer)).toBe(0);
  }, 60000);
}

for (const event of ["revoke", "back"]) {
  test(`shared image and its decoded cache are dropped on ${event}`, async () => {
    const app = await start(true);
    await app.press("id:before");
    await app.waitUntil(() => Number(app.storage().before) > 0);
    await app.press(event === "revoke" ? "id:revoke" : "role:button[Back to sharing]");
    await app.waitUntil(() => app.count("id:attachment-image") === 0);
    await app.wait(250);
    await app.press("id:after");
    await app.waitUntil(() => app.storage().after !== undefined);
    expect([app.count(viewer), app.storage().after]).toEqual([0, "0"]);
    if (event === "back") {
      await app.press("Shared build");
      await app.waitFor("id:attachment-image");
      await app.press("role:button[Image]");
      await app.waitFor(viewer);
    }
  }, 60000);
}

test("sharp image failure keeps the existing preview visible and recovers on retry", async () => {
  const app = await open("./ImageAccessProbe.tsx", {
    platform: "macos",
    width: 1560,
    height: 920,
  });
  await app.waitFor("id:attachment-image");
  await app.press("id:sharp-fail-once");
  await app.press("role:button[Image]");
  await app.waitFor(viewer);
  await app.waitFor("id:sharp-image-error");
  // Preview remains open in MediaViewer while showing the retry bar.
  expect(app.count(viewer)).toBe(1);
  expect(app.count("id:retry-sharp-image")).toBe(1);

  await app.press("id:retry-sharp-image");
  await app.waitUntil(() => app.storage()["sharp-attempts"] === "2");
  await app.waitUntil(() => app.count("id:sharp-image-error") === 0);
  expect(app.count(viewer)).toBe(1);
}, 60000);
