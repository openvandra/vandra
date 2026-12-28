import { expect, open, test } from "nsh/test";

type StabilityLog = {
  follow: boolean;
  lastPos?: { atEnd: true } | { atEnd: false; id: string; offset: number };
  earlierCalls: number;
  earlierPending: boolean;
  frames: { atEnd: boolean; id?: string; offset?: number }[];
};

function readLog(app: Awaited<ReturnType<typeof open>>): StabilityLog {
  const fallback = '{"follow":true,"earlierCalls":0,"earlierPending":false,"frames":[]}';
  return JSON.parse(app.storage()["stability-log"] ?? fallback) as StabilityLog;
}

test("scrolling up during auto loadEarlier is not yanked back to bottom", async () => {
  const app = await open("./ScrollStabilityProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 760,
  });
  await app.waitFor("id:transcript");
  await app.press("id:setup-midturn");
  // Wait for auto loadEarlier to start and stay in flight.
  await app.waitUntil(() => readLog(app).earlierPending === true, { timeout: 5000 });

  // While auto loadEarlier is still in flight, the user scrolls up into the middle.
  await app.scroll("id:transcript", -900);
  await app.waitFor("role:button[Scroll to end]");
  await app.wait(200);

  // Now the earlier page resolves and prepends 10 turns.
  await app.press("id:finish-earlier");
  await app.waitUntil(() => readLog(app).earlierPending === false, { timeout: 5000 });
  await app.wait(300);

  // Reader must remain scrolled up in the middle, never yanked back to the bottom.
  expect(app.count("role:button[Scroll to end]")).toBe(1);
  expect(readLog(app).follow).toBe(false);
});

test("at-bottom streaming with large chunks follows smoothly without atEnd flicker", async () => {
  const app = await open("./ScrollStabilityProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 760,
  });
  await app.waitFor("id:transcript");
  await app.wait(250);
  await app.press("id:clear-frames");

  for (let i = 0; i < 5; i++) {
    await app.press("id:stream-chunk");
    await app.wait(60);
  }
  await app.press("id:finish-turn");
  await app.wait(250);

  const log = readLog(app);
  const droppedFrames = log.frames.filter((f) => !f.atEnd);
  expect(droppedFrames).toEqual([]);
  expect(app.count("role:button[Scroll to end]")).toBe(0);
  expect(log.follow).toBe(true);
});

test("a reconnect keeps the reader's row and otherwise shows the latest messages", async () => {
  const app = await open("./ScrollStabilityProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 760,
  });
  await app.waitFor("id:transcript");
  await app.wait(250);
  await app.scroll("id:transcript", -500);
  await app.waitFor("role:button[Scroll to end]");
  await app.wait(250);
  const at = readLog(app).lastPos;
  if (!at || at.atEnd) throw new Error("expected a reading position");
  const y = () => app.layout(`id:transcript:message:${at.id}`)?.y ?? Number.NaN;
  const before = y();

  // The replacement still has the row being read.
  await app.press("id:reset-overlap");
  await app.wait(300);
  expect(app.count("role:button[Scroll to end]")).toBe(1);
  expect(Math.abs(y() - before)).toBeLessThanOrEqual(4);

  // New output does not move it either.
  await app.press("id:stream-chunk");
  await app.press("id:stream-chunk");
  await app.wait(250);
  expect(Math.abs(y() - before)).toBeLessThanOrEqual(4);

  // The replacement no longer has it.
  await app.press("id:reset-forward");
  await app.waitUntil(() => app.count("role:button[Scroll to end]") === 0);
  await app.wait(300);
  expect(app.texts().some((text) => text.includes("Prompt 89:"))).toBe(true);
  expect(app.count("role:button[Scroll to end]")).toBe(0);
});

async function openReading() {
  const app = await open("./ScrollStabilityProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 760,
  });
  await app.waitFor("id:transcript");
  await app.wait(250);
  await app.scroll("id:transcript", -900);
  await app.waitFor("role:button[Scroll to end]");
  await app.wait(250);
  return app;
}

test("a reader in the second replay batch returns to the same screen position", async () => {
  const app = await openReading();
  const at = readLog(app).lastPos;
  if (!at || at.atEnd) throw new Error("expected a reading position");
  const y = () => app.layout(`id:transcript:message:${at.id}`)?.y ?? Number.NaN;
  const before = y();
  await app.press("id:partial");
  await app.wait(200);
  // An automatic fallback is not a user choosing a different position.
  expect(readLog(app).lastPos).toEqual(at);
  await app.press("id:sync");
  await app.wait(400);
  expect(Math.abs(y() - before)).toBeLessThanOrEqual(4);
  expect(readLog(app).follow).toBe(false);
});

test("reset during a switch restores the destination session's cached row", async () => {
  const app = await openReading();
  await app.press("id:cached");
  await app.wait(100);
  await app.press("id:cached-reset");
  await app.press("id:release");
  await app.wait(400);
  const y = app.layout("id:transcript:message:u-110")?.y ?? Number.NaN;
  expect(Math.abs(y - app.layout("id:transcript")!.y + 12)).toBeLessThanOrEqual(4);
  expect(readLog(app).follow).toBe(false);
});

test("a reader's scroll after a reset wins over the next animation frame", async () => {
  const app = await openReading();
  await app.press("id:hold-reset");
  await app.wait(300);
  await app.scroll("id:transcript", -900);
  await app.waitFor("role:button[Scroll to end]");
  await app.press("id:release");
  await app.wait(350);
  expect(readLog(app).follow).toBe(false);
  expect(app.count("role:button[Scroll to end]")).toBe(1);
});
