import { expect, open, test } from "nsh/test";

const photo = "id:attachment-image";
const editor = "id:message:editor";
const caption = "Sample caption";
type App = Awaited<ReturnType<typeof open>>;
const calls = (app: App): string[] => JSON.parse(app.storage().calls ?? "[]");

async function send(app: App, queued = false) {
  const before = calls(app).length;
  await app.type(editor, caption);
  await app.paste(editor, { files: ["bench/pixel.png"] });
  await app.wait(350);
  await app.press(queued ? "role:button[Queue]" : "role:button[Send]");
  await app.waitUntil(() => calls(app).length > before);
}

async function start() {
  const app = await open("./SentHandoffProbe.tsx", { platform: "macos", width: 1040, height: 860 });
  await app.waitFor(editor);
  await send(app);
  return app;
}

test("the visible turn replaces its still pending outbox row before settlement", async () => {
  const app = await start();
  await app.press("Prompt");
  expect(app.count(caption)).toBe(1);
  expect(app.count(photo)).toBe(1);
  await app.press("Started");
  await app.press("History");
  await send(app, true);
  expect(app.count(caption)).toBe(2);
  expect(app.count(photo)).toBe(2);
  expect(calls(app)).toHaveLength(2);
  expect(new Set(calls(app)).size).toBe(2);
  await app.press("Double");
  await app.press("Refresh");
  expect(app.count(photo)).toBe(2);
  expect(app.count(caption)).toBe(2);
});

test("the local source bridges acceptance, receipt, prompt, live, history and reconnect", async () => {
  const app = await start();
  await app.press("Accept");
  await app.wait(100);
  for (const step of ["Started", "Prompt", "Live", "History", "Refresh", "Refresh"]) {
    await app.press(step);
    await app.wait(100);
    console.log(JSON.stringify({ step, tiles: app.count(photo), captions: app.count(caption) }));
    expect(app.count(photo)).toBe(1);
    expect(app.count(caption)).toBe(1);
  }
  expect(calls(app)).toHaveLength(1);
});

test("a queued message leaves the outbox and remains visible while starting", async () => {
  const app = await start();
  await app.press("Queued");
  await app.wait(100);
  // Its words and its picture wait together in the queue, not as two messages.
  expect(app.count(caption)).toBe(1);
  expect(app.count("id:queue:thumb:0")).toBe(1);
  expect(app.count(photo)).toBe(0);
  expect(app.count("id:pending-message:sending")).toBe(0);
  await app.press("Started");
  await app.wait(100);
  expect(app.count(caption)).toBe(1);
  expect(app.count(photo)).toBe(1);
  expect(app.count("id:queue:thumb:0")).toBe(0);
});

test("a rejected outbox message restores the file and the new draft together", async () => {
  const app = await start();
  await app.type(editor, "More words");
  await app.press("Reject");
  await app.waitFor("id:pending-message:failed");
  await app.press("role:button[Edit]");
  expect(app.value(editor)).toContain("More words");
  await app.press("role:button[Send]");
  await app.waitUntil(() => calls(app).length === 2);
  expect(app.storage().sizes).toBe("[67]");
});

test("unknown outbox delivery keeps the preview without retrying on refresh", async () => {
  const app = await start();
  await app.press("Unknown");
  await app.waitFor("id:pending-message:uncertain");
  await app.press("Refresh");
  await app.press("Refresh");
  expect(app.count("role:button[Retry]")).toBe(0);
  expect(calls(app)).toHaveLength(1);
  expect(app.count(photo)).toBe(1);
});

test("a matching id from another sender does not hide this upload", async () => {
  const app = await start();
  await app.press("Other");
  expect(app.count(caption)).toBe(2);
  expect(app.count(photo)).toBe(1);
  expect(app.count("id:pending-message:sending")).toBe(1);
});

test("a steer stays visible through the unconfirmed receipt and its recorded row", async () => {
  const app = await start();
  for (const step of ["Steering", "Steered", "Follow", "Refresh"]) {
    await app.press(step);
    await app.wait(120);
    expect(app.count(caption)).toBe(1);
    expect(app.count(photo)).toBe(1);
    expect(app.count("role:button[Retry]")).toBe(0);
    expect(calls(app)).toHaveLength(1);
  }
  expect(app.count("id:pending-message:sending")).toBe(0);
});

for (const first of ["Sync", "Early"]) {
  test(`the picture survives out-of-order mirrors starting with ${first}`, async () => {
    const app = await start();
    await app.press("Started");
    await app.wait(100);
    for (const step of [first, "Live", "History", "Sync", "History"]) {
      await app.press(step);
      await app.wait(100);
      expect(app.count(caption)).toBe(1);
      expect(app.count(photo)).toBe(1);
    }
    expect(calls(app)).toHaveLength(1);
  });
}

for (const change of ["Rewind", "Reset log", "Trim", "Removed"]) {
  test(`settled uploads do not reappear after ${change}`, async () => {
    const app = await start();
    await app.press(change === "Removed" ? "Queued" : "Steered");
    await app.wait(170);
    await app.press(change);
    await app.wait(170);
    expect(app.count("id:pending-message:sending")).toBe(0);
    expect(app.count(photo)).toBe(0);
    expect(calls(app)).toHaveLength(1);
  });
}
for (const stage of ["After unknown", "Delayed session"]) {
  test(`one confirmed image and caption survive ${stage}`, async () => {
    const app = await start();
    await app.press("Started");
    await app.wait(160);
    await app.press(stage);
    await app.wait(160);
    expect(app.count(caption)).toBe(1);
    expect(app.count(photo)).toBe(1);
    expect(app.count("id:pending-message:sending")).toBe(0);
    expect(calls(app)).toHaveLength(1);
  });
}

test("a live message from another turn cannot take this upload", async () => {
  const app = await start();
  await app.press("Started");
  await app.wait(120);
  await app.press("Different live user");
  await app.wait(160);
  expect(app.count(caption)).toBe(1);
  expect(app.count(photo)).toBe(1);
  expect(app.count("id:pending-message:sending")).toBe(1);
  expect(calls(app)).toHaveLength(1);
});
