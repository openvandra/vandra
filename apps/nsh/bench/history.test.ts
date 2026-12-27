import { open, test } from "nsh/test";

test("large history open and prepend", async () => {
  const start = performance.now();
  const app = await open("./history.tsx", { width: 900, height: 700 });
  const openMs = performance.now() - start;
  const times: number[] = [];
  for (let i = 0; i < 3; i++) {
    const before = performance.now();
    await app.press("Prepend");
    times.push(performance.now() - before);
  }
  console.log(`HISTORY ${JSON.stringify({ openMs, prependMs: times })}`);
}, 120000);
