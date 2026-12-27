import { expect, open, test } from "nsh/test";

test("tool-heavy turn streams while history is prepended", async () => {
  const start = performance.now();
  const app = await open("./heavy-history.tsx", { width: 900, height: 700 });
  const openMs = performance.now() - start;
  const metrics = () =>
    JSON.parse(
      app
        .texts()
        .find((value) => value.startsWith("METRICS "))!
        .slice(8),
    ) as { count: number; timings: number[] };
  await app.press("Stream");
  await app.waitUntil(() => metrics().count >= 2);
  const prepends: { ms: number; before: number; after: number }[] = [];
  for (let i = 0; i < 3; i++) {
    const before = metrics().count;
    const at = performance.now();
    await app.press("Prepend");
    prepends.push({ ms: performance.now() - at, before, after: metrics().count });
    await app.wait(100);
  }
  await app.waitUntil(() => metrics().count === 64, { timeout: 120000 });
  const final = metrics();
  console.log(
    `HEAVY_HISTORY ${JSON.stringify({ openMs, prepends, updates: final.count, meanWriteMs: final.timings.reduce((a, b) => a + b, 0) / final.timings.length, maxWriteMs: Math.max(...final.timings) })}`,
  );
  expect(final.count).toBe(64);
  expect(prepends[2]!.before).toBeLessThan(64);
}, 150000);
