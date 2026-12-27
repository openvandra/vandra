import { expect, open, test } from "nsh/test";

const capture = false;
const photo = "id:attachment-image";
const doc = `report-${"December-".repeat(16)}final.pdf`;

async function start(mode: string, width = 600) {
  const app = await open("./SentImagesProbe.tsx", {
    platform: "macos",
    width,
    height: 720,
    storage: { mode },
  });
  await app.waitFor(photo);
  await app.wait(300);
  if (capture) await app.screenshot(`.nsh/${mode}-${width}.png`);
  return app;
}

for (const width of [390, 600, 1140]) {
  test(`a turn and its recorded pictures share one set of tiles at ${width}`, async () => {
    const app = await start("history", width);
    const box = app.layout("id:message:frame")!;
    const last = app.layout(`${photo} >> nth=1`)!;
    console.log(JSON.stringify({ width, box, last, photos: app.count(photo) }));
    expect(app.count(photo)).toBe(2);
    expect(Math.abs(last.x + last.width - box.x - box.width)).toBeLessThan(3);
  });

  test(`sent documents fit the right edge on one line each at ${width}`, async () => {
    const app = await start("mixed", width);
    const box = app.layout("id:message:frame")!;
    const long = app.layout(`text:${doc}`)!;
    const short = app.layout("text:guide.pdf")!;
    console.log(JSON.stringify({ width, box, long, short }));
    for (const file of [long, short]) {
      expect(file.x >= box.x).toBe(true);
      expect(file.width).toBeLessThan(321);
      expect(file.height).toBeLessThan(24);
      expect(Math.abs(file.x + file.width - box.x - box.width)).toBeLessThan(18);
    }
    expect(app.count("Review the samples")).toBe(1);
    expect(app.count(photo)).toBe(2);
  });
}

test("a picture-only prompt has no separate filename cards", async () => {
  const app = await start("prompt");
  expect(app.count(photo)).toBe(2);
  const first = app.layout("id:attachment-image >> nth=0")!;
  const download = app.layout(`role:button[Download sample-${"1234567890".repeat(6)}-0.png]`)!;
  console.log(JSON.stringify({ first, download }));
  expect(download.width).toBeLessThan(65);
  expect(Math.abs(download.y - first.y)).toBeLessThan(64);
});

test("an image without words leaves only row spacing before the next message", async () => {
  const app = await start("bare");
  const tile = app.layout(photo)!;
  const next = app.layout("text:Next")!;
  console.log(JSON.stringify({ tile, next }));
  expect(next.y - tile.y - tile.height).toBeLessThan(44);
});

test("the composer releases two synthetic photos into the same local row", async () => {
  const app = await open("./SentImagesProbe.tsx", {
    platform: "macos",
    width: 600,
    height: 720,
    storage: { mode: "upload" },
  });
  await app.waitFor("role:button[Send]");
  await app.press("role:button[Send]");
  await app.waitFor("id:pending-message:sending");
  await app.wait(350);
  if (capture) await app.screenshot(".nsh/upload-600.png");
  expect(app.count(photo)).toBe(2);
  await app.type("id:message:editor", "Another message");
  expect(app.value("id:message:editor")).toBe("Another message");
});
