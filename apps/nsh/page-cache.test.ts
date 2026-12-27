import { expect, open, test } from "nsh/test";

const desktop = { platform: "macos", width: 1080, height: 900 } as const;

test("an open settings page keeps the confirmed address while offline and during an empty reset", async () => {
  const app = await open("./PageInteractionsProbe.tsx", desktop);
  await app.press("Settings");
  await app.waitFor("text:https://example.invalid");
  await app.press("Disconnect");
  await app.wait(80);
  expect(app.count("text:https://example.invalid")).toBeGreaterThan(0);
  await app.press("Reconnect");
  await app.waitFor("Syncing…");
  expect(app.count("text:https://example.invalid")).toBeGreaterThan(0);
  await app.press("Replace");
  await app.waitFor("text:https://new.example.invalid");
  expect(app.count("text:https://example.invalid")).toBe(0);
});

test("a large project can search beyond the first page and keep a local draft", async () => {
  const app = await open("./PageInteractionsProbe.tsx", desktop);
  await app.press("Many");
  await app.waitFor("Show more conversations");
  await app.type("id:message:editor", "kept");
  await app.type("id:project-search", "notes 3699");
  await app.waitFor("Session notes 3699");
  expect(app.count("Show more conversations")).toBe(0);
  expect(await app.value("id:message:editor")).toBe("kept");
});
