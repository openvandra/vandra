import { expect, open, test } from "nsh/test";

type App = Awaited<ReturnType<typeof open>>;

const editor = "id:message:editor";
const desktop = { platform: "macos" as const, width: 1100, height: 760 };

const sendLog = (app: App): { session: string; text: string; node?: string; files: number[] }[] =>
  JSON.parse(app.storage()["send-log"] ?? "[]");

async function start(storage: Record<string, string> = {}) {
  const app = await open("./LocalFirstSendProbe.tsx", {
    ...desktop,
    storage: {
      "native-preferences": JSON.stringify({
        theme: "light",
        enterSends: true,
        pictureQuality: "auto",
        language: "en",
      }),
      ...storage,
    },
  });
  await app.waitUntil(() => app.storage().ready === "yes", { timeout: 15_000 });
  await app.waitFor(editor);
  return app;
}

test("hanging sendTo never blocks typing, clears immediately, and delivers two sends in FIFO order without duplicates", async () => {
  const app = await start({ sendMode: "hold" });

  await app.type(editor, "First hanging message");
  await app.press("role:button[Send]");

  // Immediately cleared and shown as Sending in the conversation without waiting for Node.
  await app.waitUntil(() => (app.value(editor) ?? "") === "");
  await app.waitFor("id:pending-message:sending");
  expect(app.count("First hanging message")).toBe(1);
  expect(sendLog(app).map((m) => m.text)).toEqual(["First hanging message"]);

  // While First is still hanging, user can keep typing and send Second.
  await app.type(editor, "Second queued message");
  expect((await app.value(editor)) ?? "").toContain("Second queued message");
  await app.press("role:button[Send]");
  await app.waitUntil(() => (app.value(editor) ?? "") === "");

  // Second appears immediately in the transcript, but waits behind First for sendTo (strict FIFO).
  expect(app.count("Second queued message")).toBe(1);
  expect(sendLog(app).map((m) => m.text)).toEqual(["First hanging message"]);

  // Settle First -> committed row replaces Sending row with NO duplicate; Second now starts.
  await app.press("id:ctrl-ok");
  await app.waitUntil(() => sendLog(app).length === 2);
  expect(sendLog(app).map((m) => m.text)).toEqual([
    "First hanging message",
    "Second queued message",
  ]);
  expect(app.count("First hanging message")).toBe(1);

  // Settle Second -> committed row replaces Sending row with NO duplicate.
  await app.press("id:ctrl-ok");
  await app.waitUntil(() => app.count("id:pending-message:sending") === 0);
  expect(app.count("First hanging message")).toBe(1);
  expect(app.count("Second queued message")).toBe(1);
});

test("switching session while sendTo hangs leaves the other session unlocked and isolated", async () => {
  const app = await start({ sendMode: "hold" });

  await app.type(editor, "Only for S1");
  await app.press("role:button[Send]");
  await app.waitFor("id:pending-message:sending");

  // Switch to S2 while S1 send is still hanging.
  await app.press("id:ctrl-s2");
  await app.waitFor("Ready on S2");
  expect(app.count("Only for S1")).toBe(0);

  // S2 can type and send freely.
  await app.type(editor, "Message for S2");
  await app.press("role:button[Send]");
  await app.waitUntil(() => sendLog(app).length === 2);
  expect(sendLog(app)).toEqual([
    { session: "s1", text: "Only for S1", node: "nodeA", files: [] },
    { session: "s2", text: "Message for S2", node: "nodeA", files: [] },
  ]);

  // Failing S1's send while viewing S2 must NOT show S1's failure on S2 or touch S2's draft.
  await app.type(editor, "S2 draft");
  await app.press("id:ctrl-fail");
  await app.wait(200);
  expect((await app.value(editor)) ?? "").toBe("S2 draft");
  expect(app.count("Only for S1")).toBe(0);

  // Switching back to S1 shows S1's failed message intact.
  await app.press("id:ctrl-s1");
  await app.waitFor("id:pending-message:failed");
  expect(app.count("Only for S1")).toBe(1);
});

test("failed send preserves newly typed text and merges both texts when put back into the box", async () => {
  const app = await start({ sendMode: "hold" });

  await app.type(editor, "Original message");
  await app.press("role:button[Send]");
  await app.waitFor("id:pending-message:sending");

  // User types new text while Original is in flight.
  await app.type(editor, "Newly typed draft");
  expect((await app.value(editor)) ?? "").toBe("Newly typed draft");

  // Original fails -> marked Not sent in place; Newly typed draft is NOT overwritten.
  await app.press("id:ctrl-fail");
  await app.waitFor("id:pending-message:failed");
  expect((await app.value(editor)) ?? "").toBe("Newly typed draft");
  expect(app.count("Original message")).toBe(1);

  // Clicking Edit puts Original back alongside Newly typed draft without overwriting.
  await app.press("role:button[Edit]");
  await app.waitUntil(() => (app.value(editor) ?? "").includes("Original message"));
  const combined = (await app.value(editor)) ?? "";
  expect(combined).toContain("Original message");
  expect(combined).toContain("Newly typed draft");
  expect(app.count("id:pending-message:failed")).toBe(0);
});

test("Uncertain send outcome does not auto-retry and offers no Retry button", async () => {
  const app = await start({ sendMode: "uncertain" });

  await app.type(editor, "Uncertain msg");
  await app.press("role:button[Send]");
  await app.waitFor("id:pending-message:uncertain");

  expect(sendLog(app)).toHaveLength(1);
  expect(app.count("role:button[Retry]")).toBe(0);
  expect(app.count("role:button[Dismiss notice]")).toBe(1);
  expect(app.texts().join(" ")).toContain("Dismissing does not cancel");
});
