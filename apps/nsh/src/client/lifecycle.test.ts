import { expect, open, test } from "nsh/test";

async function connected(platform: "macos" | "ios") {
  const app = await open("../../LifecycleProbe.tsx", { platform });
  const counts = () => JSON.parse(app.storage().counts ?? "[]");
  await app.waitUntil(() => counts()[0] === 1);
  return { app, counts };
}

test("only phone background releases the terminal and reopens the connection once", async () => {
  const { app, counts } = await connected("ios");
  await app.setLifecycle("inactive");
  await app.setLifecycle("active");
  expect(counts().slice(0, 2)).toEqual([1, 0]);
  await app.setLifecycle("background");
  await app.waitUntil(() => counts()[1] === 1);
  await app.setLifecycle("inactive");
  await app.setLifecycle("active");
  await app.waitUntil(() => counts()[0] === 2);
  await app.setLifecycle("active");
  expect(counts().slice(0, 2)).toEqual([2, 1]);
});

test("desktop background leaves the terminal and connection running", async () => {
  const { app, counts } = await connected("macos");
  await app.setLifecycle("background");
  await new Promise((resolve) => setTimeout(resolve, 100));
  expect(counts()).toEqual([1, 0, 0]);
  await app.setLifecycle("active");
  await new Promise((resolve) => setTimeout(resolve, 200));
  expect(counts()).toEqual([1, 0, 1]);
});

test("long inactivity checks once without replacing a responsive connection", async () => {
  const { app, counts } = await connected("macos");
  await app.setLifecycle("inactive");
  await new Promise((resolve) => setTimeout(resolve, 10_100));
  await app.setLifecycle("active");
  await new Promise((resolve) => setTimeout(resolve, 200));
  expect(counts()).toEqual([1, 0, 1]);
}, 20_000);

test("a delayed foreground timer checks the existing connection once", async () => {
  const { app, counts } = await connected("macos");
  await app.press("id:jump");
  await new Promise((resolve) => setTimeout(resolve, 5500));
  expect(counts()).toEqual([1, 0, 1]);
}, 12_000);
