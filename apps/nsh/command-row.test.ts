import { expect, open, test } from "nsh/test";

const capture = false;

async function conversation(width: number) {
  const app = await open("./CommandRowProbe.tsx", { platform: "macos", width, height: 640 });
  await app.waitFor("id:list:run");
  await app.waitFor("id:message:frame");
  await app.wait(350);
  return app;
}

for (const width of [1140, 600, 390]) {
  test(`command rows and composer share the conversation column at ${width}`, async () => {
    const app = await conversation(width);
    if (capture) await app.screenshot(`.nsh/command-${width}.png`);
    const header = app.layout("id:list:work:header")!;
    const run = app.layout("id:list:run")!;
    const composer = app.layout("id:message:frame")!;
    console.log(JSON.stringify({ width, header, run, composer }));
    expect(run.x + run.width).toBeLessThan(header.x + header.width + 1);
    expect(Math.abs(header.x - composer.x)).toBeLessThan(1);
    expect(Math.abs(header.width - composer.width)).toBeLessThan(1);
    await app.waitFor("text:Ran a script");
    expect(app.texts().some((t) => t.startsWith("Searching for configuration"))).toBe(true);
  });
}

test("elapsed time advances until the turn ends, without closing expanded tools", async () => {
  const app = await conversation(960);
  const elapsed = () => app.texts().find((t) => /· 1m \d\ds/.test(t));
  const first = elapsed();
  expect(Boolean(first)).toBe(true);
  await app.press("id:list:run");
  await app.waitFor("id:search");
  await app.waitUntil(() => !!elapsed() && elapsed() !== first, { timeout: 3000 });
  expect(app.count("id:search")).toBe(1);
  await app.press("id:finish");
  await app.waitFor("text:Worked for 1m 8s");
  expect(elapsed()).toBeUndefined();
});

test("a shared turn without a user item uses the session clock and the same column", async () => {
  const app = await conversation(960);
  await app.press("id:guest");
  await app.waitFor("id:script:work:header");
  const header = app.layout("id:script:work:header")!;
  const box = app.layout("id:guest-box")!;
  expect(Math.abs(header.x - box.x)).toBeLessThan(1);
  expect(Math.abs(header.width - box.width)).toBeLessThan(1);
  expect(app.texts().some((t) => /· 1m \d\ds/.test(t))).toBe(true);
  await app.waitFor("text:Running a script");
});
