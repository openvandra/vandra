import { expect, open, test } from "nsh/test";

type App = Awaited<ReturnType<typeof open>>;
type Metrics = {
  starts: number;
  stops: number;
  cancels: number;
  rewinds: { item: string; node?: string; session?: string }[];
  sent: { session: string; text: string; files: string[] }[];
};

const probe = "./HoldTalkProbe.tsx";
const holdTarget = "id:message:hold-editor";
const editor = "id:message:editor";
// Duo outer screen (phone) and unfolded inner screen (pad).
const phone = { platform: "ios" as const, width: 466, height: 678 };
const unfolded = {
  platform: "ios" as const,
  width: 951,
  height: 669,
  modules: { nsh: { platform: { os: "ios", idiom: "pad" } } },
};
const desktop = { platform: "macos" as const, width: 1100, height: 760 };

const metrics = (app: App): Metrics =>
  JSON.parse(app.storage().metrics ?? '{"starts":0,"stops":0,"cancels":0,"rewinds":[],"sent":[]}');

const startEmptyProbe = async (
  storage: Record<string, string>,
  options: Parameters<typeof open>[1] = phone,
) => {
  const app = await open(probe, { ...options, storage: { ...storage, empty: "yes" } });
  await app.waitFor(editor);
  return app;
};

const startProbe = async (
  storage: Record<string, string>,
  options: Parameters<typeof open>[1] = phone,
) => {
  const app = await open(probe, { ...options, storage });
  await app.waitFor(editor);
  await app.waitUntil(() => (app.value(editor) ?? "").includes("Existing draft"));
  return app;
};

for (const mode of ["project", "conversation"] as const) {
  test(`${mode}: empty box with keyboard down hold-to-talk sends once`, async () => {
    const app = await startEmptyProbe({ mode });
    await app.waitFor(holdTarget);
    expect((await app.value(editor)) ?? "").toBe("");

    await app.touch([
      {
        id: 1,
        actions: [
          { type: "down", target: holdTarget },
          { type: "pause", duration: 450 },
        ],
      },
    ]);
    await app.waitFor("Release to send");
    await app.touch([{ id: 1, actions: [{ type: "up" }] }]);

    await app.waitUntil(() => metrics(app).sent.length === 1);
    const m = metrics(app);
    expect(m.sent).toEqual([
      {
        session: mode === "project" ? "made-1" : "s1",
        text: "Synthetic spoken words",
        files: [],
      },
    ]);
    expect((await app.value(editor)) ?? "").toBe("");
    await app.wait(100);
    expect(metrics(app).sent).toHaveLength(1);
  });

  test(`${mode}: hold-to-talk release sends once standalone and preserves draft and attachment`, async () => {
    const app = await startProbe({ mode });
    await app.waitFor(holdTarget);
    expect(await app.value(editor)).toBe("Existing draft");
    expect(app.shows("note.txt")).toBe(true);

    await app.touch([
      {
        id: 1,
        actions: [
          { type: "down", target: holdTarget },
          { type: "pause", duration: 450 },
        ],
      },
    ]);
    await app.waitFor("Release to send");
    await app.touch([{ id: 1, actions: [{ type: "up" }] }]);
    await app.waitUntil(() => metrics(app).sent.length === 1);
    await app.wait(200);

    const out = metrics(app);
    expect(out.sent).toHaveLength(1);
    expect(out.sent[0].text).toBe("Synthetic spoken words");
    expect(out.sent[0].files).toEqual([]);
    // Existing draft text and attachment remain intact in the composer.
    expect(await app.value(editor)).toBe("Existing draft");
    expect(app.shows("note.txt")).toBe(true);
  });

  test(`${mode}: short tap does not start recording`, async () => {
    const app = await startProbe({ mode });
    await app.waitFor(holdTarget);
    await app.touch([
      {
        id: 1,
        actions: [
          { type: "down", target: holdTarget },
          { type: "pause", duration: 120 },
          { type: "up" },
        ],
      },
    ]);
    await app.wait(250);
    expect(metrics(app).starts).toBe(0);
    expect(metrics(app).sent).toEqual([]);
    expect(app.shows("id:hold:overlay")).toBe(false);
  });

  test(`${mode}: dragging before hold delay does not start recording`, async () => {
    const app = await startProbe({ mode });
    await app.waitFor(holdTarget);
    await app.touch([
      {
        id: 1,
        actions: [
          { type: "down", target: holdTarget },
          { type: "move", position: { x: 0, y: -30 } },
          { type: "pause", duration: 450 },
          { type: "up" },
        ],
      },
    ]);
    await app.wait(150);
    expect(metrics(app).starts).toBe(0);
    expect(metrics(app).sent).toEqual([]);
  });

  test(`${mode}: slide to Cancel drops take without sending`, async () => {
    const app = await startProbe({ mode });
    await app.waitFor(holdTarget);
    await app.touch([
      {
        id: 1,
        actions: [
          { type: "down", target: holdTarget },
          { type: "pause", duration: 450 },
        ],
      },
    ]);
    await app.waitFor("id:hold:cancel");
    const origin = app.layout(holdTarget)!;
    const cancelBox = app.layout("id:hold:cancel")!;
    await app.touch([
      {
        id: 1,
        actions: [
          {
            type: "move",
            position: {
              x: cancelBox.x + cancelBox.width / 2 - origin.x,
              y: cancelBox.y + cancelBox.height / 2 - origin.y,
            },
          },
        ],
      },
    ]);
    await app.waitFor("Release to cancel");
    await app.touch([{ id: 1, actions: [{ type: "up" }] }]);
    await app.waitFor("id:hold:overlay", { state: "gone" });
    await app.wait(200);
    expect(metrics(app).sent).toEqual([]);
    expect(metrics(app).cancels).toBeGreaterThanOrEqual(1);
    expect(await app.value(editor)).toBe("Existing draft");
    expect(app.shows("note.txt")).toBe(true);
  });

  test(`${mode}: slide to Edit inserts spoken words without sending`, async () => {
    const app = await startProbe({ mode });
    await app.waitFor(holdTarget);
    await app.touch([
      {
        id: 1,
        actions: [
          { type: "down", target: holdTarget },
          { type: "pause", duration: 450 },
        ],
      },
    ]);
    await app.waitFor("id:hold:edit");
    await app.waitUntil(() => app.accessibility("id:hold:edit")?.disabled !== true);
    const origin = app.layout(holdTarget)!;
    const editBox = app.layout("id:hold:edit")!;
    await app.touch([
      {
        id: 1,
        actions: [
          {
            type: "move",
            position: {
              x: editBox.x + editBox.width / 2 - origin.x,
              y: editBox.y + editBox.height / 2 - origin.y,
            },
          },
        ],
      },
    ]);
    await app.waitFor("Release to edit");
    await app.touch([{ id: 1, actions: [{ type: "up" }] }]);
    await app.waitUntil(() => (app.value(editor) ?? "").includes("Synthetic spoken words"));
    expect(metrics(app).sent).toEqual([]);
    expect(await app.value(editor)).toContain("Existing draft");
  });

  test(`${mode}: start failure keeps existing draft text and attachment`, async () => {
    const app = await startProbe({ mode, "fail-start": "yes" });
    await app.waitFor(holdTarget);
    await app.touch([
      {
        id: 1,
        actions: [
          { type: "down", target: holdTarget },
          { type: "pause", duration: 450 },
        ],
      },
    ]);
    await app.waitFor("Couldn't start the microphone");
    await app.touch([{ id: 1, actions: [{ type: "up" }] }]);
    expect(metrics(app).sent).toEqual([]);
    expect(await app.value(editor)).toBe("Existing draft");
    expect(app.shows("note.txt")).toBe(true);
  });

  test(`${mode}: releasing before onStart finishes cancels cleanly and never sticks`, async () => {
    const app = await startProbe({ mode, "slow-start": "yes" });
    await app.waitFor(holdTarget);
    await app.touch([
      {
        id: 1,
        actions: [
          { type: "down", target: holdTarget },
          { type: "pause", duration: 450 },
        ],
      },
    ]);
    await app.waitFor("Starting microphone…");
    await app.touch([{ id: 1, actions: [{ type: "up" }] }]);
    await app.waitFor("id:hold:overlay", { state: "gone" });
    await app.waitUntil(() => metrics(app).cancels >= 1);

    // Late start completion must be stopped and ignored.
    await app.press("id:resolve-start");
    await app.waitUntil(() => metrics(app).stops >= 1);
    expect(metrics(app).sent).toEqual([]);
    expect(app.shows("id:hold:overlay")).toBe(false);
    expect(await app.value(editor)).toBe("Existing draft");

    // Subsequent hold-to-talk still works immediately.
    await app.touch([
      {
        id: 1,
        actions: [
          { type: "down", target: holdTarget },
          { type: "pause", duration: 450 },
        ],
      },
    ]);
    await app.waitFor("Release to send");
    await app.touch([{ id: 1, actions: [{ type: "up" }] }]);
    await app.waitUntil(() => metrics(app).sent.length === 1);
    expect(metrics(app).sent[0].text).toBe("Synthetic spoken words");
  });

  test(`${mode}: rejected talk send preserves spoken text alongside draft`, async () => {
    const app = await startProbe({ mode, "reject-send": "yes" });
    await app.waitFor(holdTarget);
    await app.touch([
      {
        id: 1,
        actions: [
          { type: "down", target: holdTarget },
          { type: "pause", duration: 450 },
        ],
      },
    ]);
    await app.waitFor("Release to send");
    await app.touch([{ id: 1, actions: [{ type: "up" }] }]);
    await app.waitFor("Error: Synthetic send rejected");
    await app.waitUntil(() => (app.value(editor) ?? "").includes("Synthetic spoken words"));
    const draft = (await app.value(editor)) ?? "";
    expect(draft).toContain("Synthetic spoken words");
    expect(draft).toContain("Existing draft");
    expect(app.shows("note.txt")).toBe(true);
    expect(metrics(app).sent).toEqual([]);
  });

  test(`${mode}: keyboardUp disables editor hold-to-talk so editor handles long press`, async () => {
    const viewports: Parameters<typeof open>[1][] = [
      {
        ...phone,
        modules: { nsh: { keyboardFrame: { height: 300, duration: 0 } } },
      },
      {
        platform: "ios",
        width: 951,
        height: 669,
        modules: {
          nsh: {
            platform: { os: "ios", idiom: "pad" },
            keyboardFrame: { height: 300, duration: 0 },
          },
        },
      },
    ];
    for (const viewport of viewports) {
      const app = await startProbe({ mode }, viewport);
      expect(app.shows(holdTarget)).toBe(false);
      await app.touch([
        {
          id: 1,
          actions: [
            { type: "down", target: editor },
            { type: "pause", duration: 500 },
            { type: "up" },
          ],
        },
      ]);
      await app.wait(150);
      expect(metrics(app).starts).toBe(0);
      expect(app.shows("id:hold:overlay")).toBe(false);
    }
  });

  test(`${mode}: Duo unfolded without keyboard enables hold-to-talk and Chinese labels`, async () => {
    const app = await startProbe({ mode, lang: "zh-Hans" }, unfolded);
    await app.waitFor(holdTarget);
    await app.touch([
      {
        id: 1,
        actions: [
          { type: "down", target: holdTarget },
          { type: "pause", duration: 450 },
        ],
      },
    ]);
    await app.waitFor("松开以发送");
    await app.waitUntil(() => app.accessibility("id:hold:edit")?.disabled !== true);
    const origin = app.layout(holdTarget)!;
    const cancelBox = app.layout("id:hold:cancel")!;
    await app.touch([
      {
        id: 1,
        actions: [
          {
            type: "move",
            position: {
              x: cancelBox.x + cancelBox.width / 2 - origin.x,
              y: cancelBox.y + cancelBox.height / 2 - origin.y,
            },
          },
        ],
      },
    ]);
    await app.waitFor("松开以取消");
    const editBox = app.layout("id:hold:edit")!;
    await app.touch([
      {
        id: 1,
        actions: [
          {
            type: "move",
            position: {
              x: editBox.x + editBox.width / 2 - origin.x,
              y: editBox.y + editBox.height / 2 - origin.y,
            },
          },
        ],
      },
    ]);
    await app.waitFor("松开以编辑");
    await app.touch([{ id: 1, actions: [{ type: "cancel" }] }]);
    await app.waitFor("id:hold:overlay", { state: "gone" });
  });
}

test("no voiceInput: long press on composer does nothing", async () => {
  const app = await startProbe({ mode: "no-voice" });
  expect(app.shows(holdTarget)).toBe(false);
  expect(app.shows("id:message:microphone")).toBe(false);
  await app.touch([
    {
      id: 1,
      actions: [{ type: "down", target: editor }, { type: "pause", duration: 500 }, { type: "up" }],
    },
  ]);
  await app.wait(150);
  expect(metrics(app).starts).toBe(0);
  expect(metrics(app).sent).toEqual([]);
  expect(app.shows("id:hold:overlay")).toBe(false);
});

test("macOS desktop keeps hold-to-talk off", async () => {
  for (const mode of ["project", "conversation"] as const) {
    const app = await startProbe({ mode }, desktop);
    expect(app.shows(holdTarget)).toBe(false);
    expect(app.shows("id:message:microphone")).toBe(true);
  }
});

test("conversation editing: hold-to-talk rewinds and sends as edit with no extra new message", async () => {
  const app = await startProbe({ mode: "conversation", spoken: "Edited by voice" });
  await app.waitFor("role:button[Edit from here]");
  await app.press("role:button[Edit from here]");
  await app.waitUntil(() => (app.value(editor) ?? "") === "Original message to edit");

  await app.waitFor(holdTarget);
  await app.touch([
    {
      id: 1,
      actions: [
        { type: "down", target: holdTarget },
        { type: "pause", duration: 450 },
      ],
    },
  ]);
  await app.waitFor("Release to send");
  await app.touch([{ id: 1, actions: [{ type: "up" }] }]);

  await app.waitUntil(() => metrics(app).sent.length === 1);
  const m = metrics(app);
  expect(m.rewinds).toEqual([{ item: "item-u1", node: "laptop", session: "s1" }]);
  expect(m.sent).toEqual([{ session: "s1", text: "Edited by voice", files: [] }]);
  // Edit mode finishes and the pre-edit draft and attachment return.
  await app.waitUntil(() => (app.value(editor) ?? "") === "Existing draft");
  expect(app.shows("note.txt")).toBe(true);
});

test("conversation editing: rewind failure keeps spoken words and original edit text", async () => {
  const app = await startProbe({
    mode: "conversation",
    spoken: "Edited by voice",
    "fail-rewind": "yes",
  });
  await app.waitFor("role:button[Edit from here]");
  await app.press("role:button[Edit from here]");
  await app.waitUntil(() => (app.value(editor) ?? "") === "Original message to edit");

  await app.touch([
    {
      id: 1,
      actions: [
        { type: "down", target: holdTarget },
        { type: "pause", duration: 450 },
      ],
    },
  ]);
  await app.waitFor("Release to send");
  await app.touch([{ id: 1, actions: [{ type: "up" }] }]);

  await app.waitUntil(() => (app.value(editor) ?? "").includes("Edited by voice"));
  const text = (await app.value(editor)) ?? "";
  expect(text).toContain("Edited by voice");
  expect(text).toContain("Original message to edit");
  expect(metrics(app).sent).toEqual([]);
  await app.press("id:edit-cancel");
  expect(app.value(editor)).toContain("Edited by voice");
  expect(app.value(editor)).toContain("Existing draft");
});

test("conversation editing: send failure after rewind keeps spoken words and original edit text", async () => {
  const app = await startProbe({
    mode: "conversation",
    spoken: "Edited by voice",
    "reject-send": "yes",
  });
  await app.waitFor("role:button[Edit from here]");
  await app.press("role:button[Edit from here]");
  await app.waitUntil(() => (app.value(editor) ?? "") === "Original message to edit");

  await app.touch([
    {
      id: 1,
      actions: [
        { type: "down", target: holdTarget },
        { type: "pause", duration: 450 },
      ],
    },
  ]);
  await app.waitFor("Release to send");
  await app.touch([{ id: 1, actions: [{ type: "up" }] }]);

  await app.waitUntil(() => (app.value(editor) ?? "").includes("Edited by voice"));
  const text = (await app.value(editor)) ?? "";
  expect(text).toContain("Edited by voice");
  expect(text).toContain("Original message to edit");
  expect(metrics(app).rewinds).toHaveLength(1);
  expect(metrics(app).sent).toEqual([]);
});

test("native microphone permission denied shows native settings hint without site settings wording", async () => {
  for (const check of [
    {
      lang: "zh-Hans",
      expected: "麦克风访问已关闭：请在设置中允许",
      forbidden: "站点设置",
    },
    {
      lang: "en",
      expected: "Microphone access is off: allow it in Settings.",
      forbidden: "site's settings",
    },
  ]) {
    const app = await startProbe({
      mode: "conversation",
      "fail-start": "denied",
      lang: check.lang,
    });
    await app.touch([
      {
        id: 1,
        actions: [
          { type: "down", target: holdTarget },
          { type: "pause", duration: 450 },
        ],
      },
    ]);
    await app.waitUntil(() => app.texts().some((line) => line.includes(check.expected)));
    expect(app.texts().some((line) => line.includes(check.forbidden))).toBe(false);
  }
});

test("switching session mid-send when rejected keeps spoken words and original draft in origin session", async () => {
  const app = await startProbe({
    mode: "conversation",
    "defer-send": "yes",
  });
  await app.touch([
    {
      id: 1,
      actions: [
        { type: "down", target: holdTarget },
        { type: "pause", duration: 450 },
      ],
    },
  ]);
  await app.waitFor("Release to send");
  await app.touch([{ id: 1, actions: [{ type: "up" }] }]);
  await app.waitFor("id:hold:overlay", { state: "gone" });

  // Switch away while sendTo is still in flight, then reject the in-flight send.
  await app.press("id:switch-s2");
  await app.waitUntil(() => (app.value(editor) ?? "") === "");
  await app.press("id:reject-send");
  await app.wait(100);

  // Returning to s1 shows both spoken words and original draft + attachment preserved.
  await app.press("id:switch-s1");
  await app.waitUntil(() => (app.value(editor) ?? "").includes("Synthetic spoken words"));
  const restored = (await app.value(editor)) ?? "";
  expect(restored).toContain("Synthetic spoken words");
  expect(restored).toContain("Existing draft");
  expect(app.shows("note.txt")).toBe(true);
  expect(metrics(app).sent).toEqual([]);
});

const attempts = (app: App): string[] => JSON.parse(app.storage().attempts ?? "[]");

async function startEdit(options: Record<string, string>, voice = false) {
  const app = await startProbe({ mode: "conversation", ...options }, voice ? phone : desktop);
  await app.press("role:button[Edit from here]");
  await app.waitUntil(() => app.value(editor) === "Original message to edit");
  if (voice) {
    await app.touch([
      {
        id: 1,
        actions: [
          { type: "down", target: holdTarget },
          { type: "pause", duration: 450 },
        ],
      },
    ]);
    await app.waitFor("Release to send");
    await app.touch([{ id: 1, actions: [{ type: "up" }] }]);
  } else {
    await app.type(editor, " revision");
    await app.press("role:button[Send]");
  }
  await app.waitUntil(() => metrics(app).rewinds.length === 1);
  return app;
}

function recovered(app: App, voice = false) {
  const value = app.value(editor) ?? "";
  for (const part of [
    "Existing draft",
    voice ? "Synthetic spoken words" : "revision",
    "Original message to edit",
  ])
    expect(value.split(part)).toHaveLength(2);
  expect(app.shows("note.txt")).toBe(true);
  expect(metrics(app).rewinds).toHaveLength(1);
  expect(metrics(app).sent).toEqual([]);
}

for (const mode of ["unknown", "rejected"] as const) {
  test(`Cancel edit preserves the revision after submission with ${mode} outcome`, async () => {
    const app = await startEdit({ rewind: mode, "reject-send": "yes" });
    if (mode === "unknown") await app.waitFor("id:edit-check-rewind");
    else await app.waitUntil(() => attempts(app).length === 1);
    await app.type(editor, " newer");
    await app.press("id:edit-cancel");
    await app.waitFor("id:edit-cancel", { state: "gone" });
    recovered(app);
    expect(app.value(editor)).toContain("newer");
    expect(attempts(app)).toHaveLength(mode === "rejected" ? 1 : 0);
  });
}

test("stopping a pending rewind preserves the latest edit and ignores late success", async () => {
  const app = await startEdit({ rewind: "hold" });
  await app.type(editor, " newer");
  await app.press("id:edit-cancel");
  await app.press("id:release");
  await app.waitFor("id:edit-cancel", { state: "gone" });
  recovered(app);
  expect(app.value(editor)).toContain("newer");
  expect(attempts(app)).toEqual([]);
});

for (const mode of ["hold", "unknown", "rejected"] as const) {
  test(`leaving an edit with ${mode} outcome retains text and files without resending`, async () => {
    const app = await startEdit({ rewind: mode, "reject-send": "yes", "keep-mounted": "yes" });
    if (mode === "unknown") await app.waitFor("id:edit-check-rewind");
    if (mode === "rejected") await app.waitUntil(() => attempts(app).length === 1);
    await app.press("id:switch-s2");
    if (mode === "hold") await app.press("id:release");
    expect(app.value(editor) ?? "").toBe("");
    await app.press("id:switch-s1");
    recovered(app);
    expect(attempts(app)).toHaveLength(mode === "rejected" ? 1 : 0);
  });
}

for (const path of ["away", "back", "voice", "stop"] as const) {
  test(`edit rejected before outbox after ${path} merges into the latest origin draft exactly once`, async () => {
    const app = await startEdit({ "defer-send": "yes" }, path === "voice");
    await app.waitUntil(() => attempts(app).length === 1);
    if (path === "stop") await app.press("id:edit-cancel");
    else {
      await app.press("id:switch-s2");
      await app.type(editor, "B draft");
      if (path !== "away") await app.press("id:switch-s1");
    }
    if (path !== "away") await app.type(editor, " extra");
    await app.press("id:reject-send");
    if (path === "away") {
      expect(app.value(editor)).toBe("B draft");
      await app.press("id:switch-s1");
    }
    recovered(app, path === "voice");
    if (path !== "away") expect(app.value(editor)).toContain("extra");
    if (path === "back" || path === "voice") {
      await app.type(editor, " again");
      expect(app.value(editor)?.split("extra")).toHaveLength(2);
      expect(app.value(editor)?.split("again")).toHaveLength(2);
      recovered(app, path === "voice");
    }
    if (path !== "stop") {
      await app.press("id:switch-s2");
      expect(app.value(editor)).toBe("B draft");
      await app.press("id:switch-s1");
      recovered(app, path === "voice");
    }
    expect(attempts(app)).toHaveLength(1);
  });
}

for (const result of ["success", "unknown"]) {
  test(`an edit handed off after remount with ${result} outcome never duplicates as a draft`, async () => {
    const app = await startEdit({ "defer-send": "yes" });
    await app.waitUntil(() => attempts(app).length === 1);
    await app.press("id:switch-s2");
    await app.press("id:switch-s1");
    await app.type(editor, " new draft");
    await app.press(result === "success" ? "id:release" : "id:unknown-send");
    if (result === "success") {
      await app.waitUntil(() => metrics(app).sent.length === 1);
      expect(metrics(app).sent[0].text).toContain("revision");
      expect(metrics(app).sent[0].session).toBe("s1");
    } else {
      expect(app.count("id:pending-message:uncertain")).toBe(1);
      expect(app.count("role:button[Retry]")).toBe(0);
    }
    expect(attempts(app)).toHaveLength(1);
    expect(attempts(app)[0]).toHaveLength(26);
    expect(app.value(editor)).toContain("new draft");
    expect(app.value(editor)).toContain("Existing draft");
    expect(app.value(editor)?.includes("revision")).toBe(false);
    expect(app.shows("note.txt")).toBe(true);
  });
}

test("putting back a failed message during an edit survives explicit cancel", async () => {
  const app = await startProbe({ mode: "conversation", "reject-send": "yes" }, desktop);
  await app.press("role:button[Send]");
  await app.waitFor("id:pending-message:failed");
  await app.type(editor, "fresh");
  await app.press("role:button[Edit from here]");
  await app.type(editor, " discard this");
  await app.press("role:button[Edit]");
  await app.press("id:edit-cancel");
  expect(app.value(editor)).toContain("Existing draft");
  expect(app.value(editor)).toContain("fresh");
  expect(app.value(editor)?.includes("discard this")).toBe(false);
  expect(app.shows("note.txt")).toBe(true);
  expect(attempts(app)).toHaveLength(1);
});

for (const mode of ["project", "conversation"]) {
  test(`forgetting a Network while ${mode} is busy cannot restore its private draft`, async () => {
    const app =
      mode === "conversation"
        ? await startEdit({ rewind: "hold" })
        : await startProbe({ mode, "defer-send": "yes" });
    if (mode === "project") {
      await app.touch([
        {
          id: 1,
          actions: [
            { type: "down", target: holdTarget },
            { type: "pause", duration: 450 },
          ],
        },
      ]);
      await app.waitFor("Release to send");
      await app.touch([{ id: 1, actions: [{ type: "up" }] }]);
      await app.waitUntil(() => attempts(app).length === 1);
    }
    await app.press("id:forget");
    await app.waitUntil(() => app.storage().forgotten === "yes");
    await app.press(mode === "conversation" ? "id:release" : "id:reject-send");
    await app.press("id:inspect");
    expect(app.storage().kept).toBe("[]");
    expect(metrics(app).sent).toEqual([]);
  });
}

test("a late project voice failure after switching away and back keeps spoken and newly typed words", async () => {
  const app = await startProbe({ mode: "project", "defer-send": "yes" });
  await app.touch([
    {
      id: 1,
      actions: [
        { type: "down", target: holdTarget },
        { type: "pause", duration: 450 },
      ],
    },
  ]);
  await app.waitFor("Release to send");
  await app.touch([{ id: 1, actions: [{ type: "up" }] }]);
  await app.waitUntil(() => attempts(app).length === 1);
  await app.press("id:switch-s2");
  await app.press("id:switch-s1");
  await app.type(editor, " extra");
  await app.press("id:reject-send");
  await app.wait(100);
  await app.type(editor, " more");
  const value = app.value(editor) ?? "";
  for (const part of ["Synthetic spoken words", "Existing draft", "extra", "more"])
    expect(value.split(part)).toHaveLength(2);
  expect(app.shows("note.txt")).toBe(true);
  expect(attempts(app)).toHaveLength(1);
});
