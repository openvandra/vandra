import { expect, open, test } from "nsh/test";

test("two accounts new conversation (wide) shows rail, same-tier distinction, and account in trigger", async () => {
  const app = await open("./AccountsGallery.tsx", { platform: "macos", width: 960, height: 760 });
  await app.waitUntil(() => app.storage()["accounts-ready"] === "true");
  await app.press("id:gallery-accounts-new-wide");
  expect(app.count("id:demo-accounts-new-wide")).toBe(1);
  // Closed trigger identifies both the default account ("Antigravity · Default") and model ("Gemini 2.5 Pro").
  await app.waitUntil(() => {
    const texts = app.texts();
    return texts.includes("Antigravity · Default") && texts.includes("Gemini 2.5 Pro");
  });
  await app.press("id:picker-accounts-new-wide");
  await app.waitFor("Default sign-in");
  const openTexts = app.texts();
  expect(openTexts.includes("Default")).toBe(true);
  expect(openTexts.includes("Work")).toBe(true);
  expect(openTexts.some((text) => text.includes("96%"))).toBe(true);
  expect(openTexts.some((text) => text.includes("d ago"))).toBe(false);
  // newWorkDisabled Antigravity CLI must not appear.
  expect(openTexts.some((text) => text.includes("Antigravity CLI"))).toBe(false);
  await app.press("Work");
  await app.waitFor("Gemini 2.5 Flash");
  await app.press("Gemini 2.5 Flash");
  await app.waitUntil(() => !!app.storage()["fixture-agent-account-choice"]);
  expect(JSON.parse(app.storage()["fixture-agent-account-choice"])).toEqual({
    agent: "agy-acp",
    choice: { provider: "acct-work", model: "acct-flash", effort: "" },
  });
  await app.waitUntil(() => {
    const texts = app.texts();
    return texts.includes("Antigravity · Work") && texts.includes("Gemini 2.5 Flash");
  });
});

test("two accounts new conversation (narrow) renders grouped cards cleanly", async () => {
  const app = await open("./AccountsGallery.tsx", { platform: "macos", width: 390, height: 760 });
  await app.waitUntil(() => app.storage()["accounts-ready"] === "true");
  await app.press("id:gallery-accounts-new-narrow");
  expect(app.count("id:demo-accounts-new-narrow")).toBe(1);
  await app.press("id:picker-accounts-new-narrow");
  await app.waitFor("Default");
  expect(app.texts().includes("Work")).toBe(true);
});

test("existing locked account session shows account in trigger and header with own quota only", async () => {
  const app = await open("./AccountsGallery.tsx", { platform: "macos", width: 960, height: 760 });
  await app.waitUntil(() => app.storage()["accounts-ready"] === "true");
  await app.press("id:gallery-accounts-session");
  expect(app.count("id:demo-accounts-session")).toBe(1);
  // Closed trigger includes both account name ("Antigravity · Work") and model ("Gemini 2.5 Pro").
  await app.waitUntil(() => {
    const texts = app.texts();
    return texts.includes("Antigravity · Work") && texts.includes("Gemini 2.5 Pro");
  });
  await app.press("id:picker-accounts-session");
  await app.waitFor("Gemini 2.5 Flash");
  const texts = app.texts();
  // Header shows Work once (no duplicate small "Work 64%" heading row), tier, and 64% quota.
  expect(texts.filter((text) => text === "Work").length).toBe(1);
  expect(texts.includes("Google AI Ultra")).toBe(true);
  expect(texts.some((text) => text.includes("64%"))).toBe(true);
  expect(texts.some((text) => text.includes("Default sign-in"))).toBe(false);
  expect(texts.some((text) => text.includes("96%"))).toBe(false);
  expect(texts.some((text) => text.includes("not listed"))).toBe(false);
  expect(texts.some((text) => text.includes("d ago"))).toBe(false);
});

test("signed-out account shows concise trigger and single full warning on the right", async () => {
  const app = await open("./AccountsGallery.tsx", { platform: "macos", width: 960, height: 760 });
  await app.waitUntil(() => app.storage()["accounts-ready"] === "true");
  await app.press("id:gallery-accounts-signed-out");
  expect(app.count("id:demo-accounts-signed-out")).toBe(1);
  await app.waitUntil(() => app.texts().some((text) => text.startsWith("linux-box only ·")));
  const closedTexts = app.texts();
  expect(closedTexts.includes("Antigravity")).toBe(true);
  expect(closedTexts.includes("Expired")).toBe(true);
  expect(closedTexts.includes("Signed out")).toBe(true);
  expect(
    closedTexts.some((text) =>
      text.includes("Expired is signed out. Sign in again or choose another model."),
    ),
  ).toBe(false);
  expect(app.count("id:provider-save")).toBe(0);
  expect(app.count("id:provider-delete")).toBe(0);
  await app.press("id:picker-accounts-signed-out");
  await app.waitFor("Expired is signed out. Sign in again or choose another model.");
  // Full signed-out sentence appears once on the right; no duplicate top "not available" banner
  // and no grey "Default" model row under Expired (only the left-rail "Default" account tab).
  const openTexts = app.texts();
  expect(
    openTexts.filter((text) =>
      text.includes("Expired is signed out. Sign in again or choose another model."),
    ).length,
  ).toBe(1);
  expect(openTexts.some((text) => text.includes("is not available now"))).toBe(false);
  expect(openTexts.filter((text) => text === "Default").length).toBe(1);
});

test("single account preserves original layout and label", async () => {
  const app = await open("./AccountsGallery.tsx", { platform: "macos", width: 960, height: 760 });
  await app.waitUntil(() => app.storage()["accounts-ready"] === "true");
  await app.press("id:gallery-accounts-single");
  expect(app.count("id:demo-accounts-single")).toBe(1);
  await app.press("id:picker-accounts-single");
  await app.waitFor("Default Pro");
  expect(app.texts().some((text) => text.includes("Default sign-in"))).toBe(false);
});

test("dual exit host merges same-node exits, labels offline duplicate host, and filters by agent", async () => {
  const app = await open("./AccountsGallery.tsx", { platform: "macos", width: 960, height: 760 });
  await app.waitUntil(() => app.storage()["accounts-ready"] === "true");
  await app.press("id:gallery-accounts-dual-exit");
  expect(app.count("id:demo-accounts-dual-exit")).toBe(1);
  await app.press("id:picker-accounts-dual-exit");
  await app.waitFor("Studio Mac mini (host-a)");
  const texts = app.texts();
  expect(texts.some((text) => text.includes("Studio Mac mini (host-b) · Offline"))).toBe(true);
});

test("empty models layout renders clean empty state, keeps unavailability notice, and hides custom input", async () => {
  const app = await open("./AccountsGallery.tsx", { platform: "macos", width: 960, height: 760 });
  await app.waitUntil(() => app.storage()["accounts-ready"] === "true");
  await app.press("id:gallery-accounts-empty-models");
  expect(app.count("id:demo-accounts-empty-models")).toBe(1);
  await app.press("id:picker-accounts-empty-models");
  await app.waitFor("No models yet");
  const openTexts = app.texts();
  // Non-signed-out unavailability still keeps the top notice.
  expect(openTexts.some((text) => text.includes("Default is not available now"))).toBe(true);
  expect(openTexts.some((text) => text.includes("Another model's id"))).toBe(false);
});
