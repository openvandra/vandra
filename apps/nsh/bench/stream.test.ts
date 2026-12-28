import { expect, open, test } from "nsh/test";

test("streaming follows the tail until the reader scrolls away", async () => {
  const start = performance.now();
  const app = await open("./StreamProbe.tsx", { width: 1000, height: 760 });
  await app.waitUntil(() => Number(app.storage().ticks) >= 50, { timeout: 30000 });
  expect(app.storage().following).toBe("true");
  await app.scroll("id:transcript", -1200);
  await app.waitUntil(() => app.storage().following === "false");
  await app.waitUntil(() => app.storage().ticks === "300", { timeout: 60000 });
  console.log(`STREAM elapsed_ms=${performance.now() - start}`);
  expect(app.storage().following).toBe("false");
  for (let step = 0; step < 20 && app.storage().following !== "true"; step++) {
    await app.scroll("id:transcript", 1600);
  }
  await app.waitUntil(() => app.storage().following === "true");
}, 120000);
