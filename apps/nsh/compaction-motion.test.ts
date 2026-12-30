import { expect, open, test } from "nsh/test";

const label = "text:Summarizing conversation";
async function conversation(reducedMotion = false) {
  const app = await open("./CompactionProbe.tsx", {
    platform: "macos",
    width: 360,
    height: 580,
    reducedMotion,
  });
  await app.waitFor(label);
  const elapsed = () => app.texts().find((s) => s.startsWith("· 1m "));
  return { app, elapsed };
}

test("a live summary keeps its own clock across silence, remount and reconnect", async () => {
  const { app, elapsed } = await conversation();
  await app.waitUntil(() => !!elapsed());
  const first = elapsed();
  const x = app.layout(label)!.x;
  await app.waitUntil(() => elapsed() !== first, { timeout: 3000 });
  expect(app.layout(label)!.x).toBe(x);
  await app.press("id:switch");
  await app.waitUntil(() => !elapsed());
  await app.press("id:switch");
  await app.waitUntil(() => !!elapsed());
  await app.press("id:connect");
  await app.waitUntil(() => !elapsed());
  expect(app.count(label)).toBe(1);
  await app.press("id:connect");
  await app.waitUntil(() => !!elapsed());
  await app.press("id:done");
  await app.waitFor("text:Conversation summarized");
  expect(elapsed()).toBeUndefined();
  await app.press("text:Show summary");
  await app.waitFor("text:Field notes");
});

for (const end of ["cancel", "fail"]) {
  test(`a same-id ${end} notice replaces the live summary immediately`, async () => {
    const { app, elapsed } = await conversation();
    await app.press(`id:${end}`);
    await app.waitFor(`text:${end}`);
    expect(app.count(label)).toBe(0);
    expect(elapsed()).toBeUndefined();
  });
}

test("reduced motion keeps the time but a missing start never borrows the turn clock", async () => {
  const { app, elapsed } = await conversation(true);
  await app.waitUntil(() => !!elapsed());
  await app.press("id:unknown");
  await app.waitUntil(() => !elapsed());
  await app.waitFor(label);
});

test("a completed live marker can precede the transcript without a summary", async () => {
  const { app, elapsed } = await conversation();
  await app.waitUntil(() => !!elapsed());
  await app.press("id:empty");
  await app.waitFor("text:Conversation summarized");
  expect(elapsed()).toBeUndefined();
});

for (const state of ["same", "stopping"]) {
  test(`the ${state} state leaves no running divider clock`, async () => {
    const { app, elapsed } = await conversation();
    await app.waitUntil(() => !!elapsed());
    await app.press(`id:${state}`);
    await app.waitUntil(() => !elapsed());
    expect(app.count(label)).toBe(1);
  });
}
