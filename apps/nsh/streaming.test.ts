import { expect, open, test } from "nsh/test";

// An item changes in place, under one id, while its row stays on screen.
// The view draws an item's content once: it has to follow the item itself.
const probe = async (name: string) => {
  const app = await open("./StreamingProbe.tsx", { width: 960, height: 760 });
  await app.press(`id:show-${name}`);
  return app;
};
const reads = (app: Awaited<ReturnType<typeof open>>, text: string) =>
  app.waitUntil(() => app.texts().includes(text), { timeout: 3000 });

test("a streamed reply ends whole on screen", async () => {
  const app = await probe("answer");
  await reads(app, "Synthet");
  await app.press("id:next");
  await app.press("id:next");
  await reads(app, "Synthetic reply, streamed whole.");
  expect(app.texts().includes("Synthet")).toBe(false);
});

for (const [name, before, after] of [
  ["notice", "Synthetic notice", "Synthetic notice, updated"],
  ["plan", "First step", "First step, reworded"],
  ["files", "first.txt", "second.txt"],
  ["orphan", "Partial out", "Partial output, whole."],
] as const)
  test(`a changed ${name} is shown as it is now`, async () => {
    const app = await probe(name);
    await reads(app, before);
    await app.press("id:next");
    await reads(app, after);
  });

test("a compaction's summary can be read once it is written", async () => {
  const app = await probe("compaction");
  await app.press("id:next");
  await app.press("Show summary");
  await reads(app, "Synthetic summary.");
});

test("a call opened while it runs shows its output and image, still open", async () => {
  const app = await probe("tool");
  await app.press("id:call");
  await reads(app, "Result not available in loaded history.");
  await app.press("id:next");
  await reads(app, "Synthetic output.");
  expect(app.count("id:tool-output")).toBe(1);
  await app.press("role:button[Load image]");
  await app.waitUntil(() => app.storage()["requested-blob"] === "image/read");
});

test("a call's picture is the one its result has now", async () => {
  const app = await probe("images");
  await app.waitFor("role:button[Load image]");
  await app.press("id:next");
  await app.press("role:button[Load image]");
  await app.waitUntil(() => !!app.storage()["requested-blob"]);
  expect(app.storage()["requested-blob"]).toBe("image/second");
});

test("a reply can be picked once the selection takes more than a start", async () => {
  const app = await probe("answer");
  await reads(app, "Synthet");
  await app.press("id:selection-mode");
  await app.waitFor("id:share-select:answer");
});

test("a desktop image-only read retains its input label, output box and picture", async () => {
  const app = await probe("picture");
  await app.press("id:call");
  await app.waitFor("role:button[Load image]");
  expect(app.texts().includes("Tool input")).toBe(true);
  expect(app.count("id:tool-output")).toBe(1);
});
