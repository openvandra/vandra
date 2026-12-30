import { expect, open, test } from "nsh/test";

test("the Mac window can lose focus for ten seconds and hide without a disconnect", async () => {
  const app = await open("../../LifecycleProbe.tsx", { platform: "macos" });
  const state = () => app.window("main").state();
  const counts = () => JSON.parse(app.storage().counts ?? "[]");
  const healthy = () => expect(counts().slice(0, 2)).toEqual([1, 0]);
  await app.waitUntil(() => counts()[0] === 1);
  await app.waitUntil(() => !!state()?.focused);
  await app.press("id:blur");
  await app.waitUntil(() => state()?.focused === false && !!state()?.visible);
  const away = Date.now();
  await new Promise((resolve) => setTimeout(resolve, 10_200));
  expect(state()?.focused).toBe(false);
  expect(Date.now() - away).toBeGreaterThan(10_000);
  healthy();
  await app.waitUntil(() => !!state()?.focused, { timeout: 6000 });
  await app.waitUntil(() => counts()[2] >= 1);
  expect(counts()).toEqual([1, 0, 1]);
  await app.press("id:hide");
  await app.waitUntil(() => state()?.visible === false);
  healthy();
  await app.waitUntil(() => !!state()?.visible && !!state()?.focused, { timeout: 6000 });
  await new Promise((resolve) => setTimeout(resolve, 300));
  expect(counts()).toEqual([1, 0, 2]);
  console.log("Focus lost for over 10s, hidden and restored. Opens, ends, replies", counts());
}, 40_000);
