import { expect, open, test } from "nsh/test";

test("live file_show recovers from a 0-height startup viewport and from TranscriptMedia replacement on reconnect", async () => {
  const app = await open("./ImageRecoveryProbe.tsx", {
    platform: "macos",
    width: 900,
    height: 760,
  });
  await app.waitFor("id:expand-viewport");

  // Wait past the 500 ms recovery measurement while height is 0 to confirm
  // zero-height layout does not trigger premature reads.
  await app.wait(750);
  expect(app.texts().some((t) => t.includes("LOADED=0 READS=0"))).toBe(true);

  // Expanding from 0 height (startup layout / Duo unfold) triggers immediate recovery.
  await app.press("id:expand-viewport");
  await app.waitUntil(() => app.texts().some((t) => t.includes("LOADED=1 READS=1")), {
    timeout: 10000,
  });
  expect(app.count("role:button[live-shot.png]")).toBe(1);

  // Replacing TranscriptMedia on reconnect must immediately re-register mounted
  // watchers via mediaRevision and load the image again without scrolling.
  await app.press("id:reconnect-replace");
  await app.waitUntil(() => app.texts().some((t) => t.includes("LOADED=1 READS=2")), {
    timeout: 10000,
  });
  expect(app.count("role:button[live-shot.png]")).toBe(1);

  // Collapse viewport to 0 and replace TranscriptMedia past the 500 ms window.
  // A reconnect at zero height may read once more, but never repeatedly.
  await app.press("id:collapse-viewport");
  await app.wait(100);
  await app.press("id:reconnect-replace");
  await app.wait(1500);
  expect(app.texts().some((t) => /LOADED=[01] READS=[23]$/.test(t))).toBe(true);

  // Restoring to the exact same 600pt height must show the picture again with
  // at most that one read.
  await app.press("id:expand-viewport");
  await app.waitUntil(() => app.texts().some((t) => t.includes("LOADED=1 READS=3")), {
    timeout: 10000,
  });
  expect(app.count("role:button[live-shot.png]")).toBe(1);
}, 60000);
