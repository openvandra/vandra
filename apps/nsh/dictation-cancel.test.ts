import { expect, open, test } from "nsh/test";

// The microphone's permission is pending in each: what leaves it must drop
// the take, and what merely covers the app must not.
const asking = async () => {
  const app = await open("./DictationProbe.tsx", { width: 800, height: 600 });
  const events = (): string[] => JSON.parse(app.storage().events ?? "[]");
  await app.press("id:message:microphone");
  await app.waitUntil(() => events().includes("asked"));
  return { app, events };
};
const failed = "Couldn't start the microphone";

test("a page closed while dictation starts lets the microphone go", async () => {
  const { app, events } = await asking();
  await app.press("id:close-page");
  await app.waitUntil(() => events().includes("abandoned"));
  await app.press("id:allow");
  await app.waitUntil(() => events().includes("stopped 1"));
  expect(events()).toEqual(["asked", "abandoned", "stopped 1"]);
});

test("the background drops a starting dictation without calling it a failure", async () => {
  const { app, events } = await asking();
  await app.setLifecycle("background");
  await app.waitUntil(() => events().includes("abandoned"));
  await app.setLifecycle("active");
  await app.waitUntil(() => !app.texts().includes("Starting…"));
  await app.press("id:allow");
  await app.waitUntil(() => events().includes("stopped 1"));
  expect(events()).toEqual(["asked", "abandoned", "stopped 1"]);
  expect(app.texts().some((text) => text.includes(failed))).toBe(false);
  // Back to rest, not to a take that records nothing.
  await app.press("id:message:microphone");
  await app.waitUntil(() => events().filter((event) => event === "asked").length === 2);
});

test("a permission prompt over the app does not cancel the take that asked", async () => {
  const { app, events } = await asking();
  await app.setLifecycle("inactive");
  await app.press("id:allow");
  await app.setLifecycle("active");
  await app.waitUntil(() => events().includes("sent"));
  expect(events()).toEqual(["asked", "sent"]);
});
