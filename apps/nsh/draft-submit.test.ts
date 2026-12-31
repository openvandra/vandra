import { expect, open, test } from "nsh/test";

const second = "id:sidebar-row:second >> role:button >> nth=0";
// Until the selection reaches the next frame, the home editor has the same ID.
const conversationEditor = "id:agent-app-dock >> id:message:editor";

test("retrying after creation fails preserves a pasted image and text", async () => {
  const app = await open("./DraftProbe.tsx", {
    width: 1000,
    height: 800,
    storage: { "reject-once": "yes" },
  });
  const editor = "id:message:editor";
  await app.type(editor, "Synthetic retry");
  await app.paste(editor, { files: ["bench/pixel.png"] });
  await app.wait(300);
  await app.keyboard.press("enter");
  await app.waitUntil(() => app.storage()["reject-once"] === "done");
  await app.press("role:button[Send]");
  await app.waitUntil(() => !!app.storage()["sent-message"]);
  expect(app.storage()["sent-message"]).toBe("Synthetic retry");
  expect(app.storage()["sent-files"]).toBe("[67]");
});

test("cancelled marked text stays out of a pasted and submitted draft", async () => {
  const app = await open("./DraftProbe.tsx", { width: 1000, height: 800 });
  const editor = "id:message:editor";
  await app.type(editor, "prefix ");
  await app.compose(editor, "ni");
  await app.compose(editor, "nihao");
  await app.compose(editor, "");
  await app.paste(editor, { text: "\u4f60\u597d" });
  await app.keyboard.press("enter");
  await app.waitUntil(() => !!app.storage()["sent-message"]);
  expect(app.storage()["sent-message"]).toBe("prefix \u4f60\u597d");
});

test("scratch draft submits through Send", async () => {
  const app = await open("./DraftProbe.tsx", { width: 1000, height: 800 });
  await app.type("id:message:editor", "Synthetic scratch message");
  await app.press("role:button[Send]");
  await app.waitUntil(() => !!app.storage()["sent-message"]);
  expect(app.storage()["created-project"]).toBe('""');
  expect(app.storage()["created-provider"]).toBe("synthetic-provider");
  expect(app.storage()["sent-message"]).toBe("Synthetic scratch message");
});

test("scratch draft submits through Enter", async () => {
  const app = await open("./DraftProbe.tsx", { width: 1000, height: 800 });
  await app.type("id:message:editor", "Synthetic keyboard message");
  await app.keyboard.press("enter");
  await app.waitUntil(() => !!app.storage()["sent-message"]);
  expect(app.storage()["created-project"]).toBe('""');
  expect(app.storage()["created-provider"]).toBe("synthetic-provider");
  expect(app.storage()["sent-message"]).toBe("Synthetic keyboard message");
});

test("a delayed creation sends to its original session without replacing another draft", async () => {
  const app = await open("./DraftProbe.tsx", {
    platform: "macos",
    width: 1000,
    height: 800,
    storage: { defer: "yes" },
  });
  const editor = "id:message:editor";
  await app.type(editor, "First draft");
  await app.keyboard.press("enter");
  await app.waitUntil(() => app.storage().defer === "waiting");
  await app.press(second);
  await app.waitUntil(() => app.storage()["opened-session"] === "second");
  await app.wait(200);
  await app.type(editor, "Second draft");
  // Re-selecting the same row releases the original creation in DraftProbe.
  await app.press(second);
  await app.waitUntil(() => app.storage()["sent-message"] === "First draft");
  expect(app.storage()["sent-session"]).toBe("synthetic-session");
  await app.press("role:button[Send]");
  await app.waitUntil(() => app.storage()["second-message"] === "Second draft");
  expect(app.storage()["sent-origin"]).toBe("synthetic-node/second");
  expect(app.storage()["opened-session"]).toBe("second");
});

test("a failed first upload keeps editable text and attachments for the created id", async () => {
  const app = await open("./DraftProbe.tsx", {
    width: 1000,
    height: 800,
    storage: { "upload-failure": "yes" },
  });
  const editor = "id:message:editor";
  await app.type(editor, "Keep");
  await app.paste(editor, { files: ["bench/pixel.png"] });
  await app.wait(300);
  await app.keyboard.press("enter");
  await app.waitUntil(() => app.storage()["upload-failure"] === "synthetic-session");
  await app.type(editor, " editing");
  await app.press("role:button[Send]");
  await app.waitUntil(() => !!app.storage()["sent-message"]);
  expect(app.storage().creations).toBe("1");
  expect(app.storage()["sent-session"]).toBe("synthetic-session");
  expect(app.storage()["sent-message"]).toBe("Keep editing");
  expect(app.storage()["sent-files"]).toBe("[67]");
});

test("a first-message retry stops if only the prepared account changed", async () => {
  const app = await open("./DraftProbe.tsx", {
    width: 1000,
    height: 800,
    storage: { "checkout-mode": "yes", "upload-failure": "yes", "changed-provider": "yes" },
  });
  await app.type("id:message:editor", "Keep the draft");
  await app.keyboard.press("enter");
  await app.waitUntil(() => app.storage()["upload-failure"] === "session-a");
  await app.press("role:button[Send]");
  await app.waitUntil(() =>
    app.texts().some((text) => text.includes("The selected agent or account changed")),
  );
  expect(app.storage().creations).toBe("1");
  expect(app.storage()["sent-message"]).toBeUndefined();
  expect(app.value("id:message:editor")).toBe("Keep the draft");
});

test("a message refused while the Node is away can be put back in the box with its text and files", async () => {
  const app = await open("./DraftProbe.tsx", {
    platform: "macos",
    width: 1000,
    height: 800,
    storage: { "refuse-once": "yes" },
  });
  await app.press(second);
  const editor = conversationEditor;
  await app.waitFor(editor);
  await app.type(editor, "Synthetic refusal");
  await app.paste(editor, { files: ["bench/pixel.png"] });
  await app.wait(300);
  await app.keyboard.press("enter");
  await app.waitUntil(() => app.storage()["refuse-once"] === "done");
  await app.waitUntil(() => app.count("Error: The Node is disconnected.") > 0);
  await app.press("role:button[Edit]");
  await app.waitUntil(() => (app.value(editor) ?? "").includes("Synthetic refusal"));
  await app.press("role:button[Send]");
  await app.waitUntil(() => !!app.storage()["second-message"]);
  expect(app.storage()["second-message"]).toBe("Synthetic refusal");
  expect(app.storage()["second-files"]).toBe("[67]");
});

for (const target of ["a", "b"]) {
  test(`failed upload on checkout A retries on checkout ${target.toUpperCase()}`, async () => {
    const app = await open("./DraftProbe.tsx", {
      width: 1000,
      height: 800,
      storage: { "checkout-mode": "yes", "upload-failure": "yes" },
    });
    const editor = "id:message:editor";
    await app.type(editor, "Draft");
    await app.paste(editor, { files: ["bench/pixel.png"] });
    await app.wait(300);
    await app.keyboard.press("enter");
    await app.waitUntil(() => app.storage()["upload-failure"] === "session-a");
    expect(app.storage()["created-project"]).toBe('"/synthetic/project/a"');
    if (target === "b") await app.press("id:checkout-b");
    await app.type(editor, " revised");
    await app.press("role:button[Send]");
    await app.waitUntil(() => !!app.storage()["sent-message"]);
    expect(app.storage().creations).toBe(target === "a" ? "1" : "2");
    expect(app.storage()["created-project"]).toBe(JSON.stringify(`/synthetic/project/${target}`));
    expect(app.storage()["sent-session"]).toBe(`session-${target}`);
    expect(app.storage()["sent-message"]).toBe("Draft revised");
    expect(app.storage()["sent-files"]).toBe("[67]");
  });
}

test("oversized pasted text becomes an attachment in a new conversation", async () => {
  const app = await open("./DraftProbe.tsx", { width: 1000, height: 800 });
  const editor = "id:message:editor";
  await app.paste(editor, { text: "\u4f60".repeat(22000) });
  await app.press("role:button[Send]");
  await app.waitUntil(() => app.storage()["sent-message"] !== undefined);
  expect(app.storage().creations).toBe("1");
  expect(app.storage()["sent-message"]).toBe("");
  expect(app.storage()["sent-files"]).toBe("[66000]");
});

test("typing past the UTF-8 limit blocks submission before conversation creation", async () => {
  const app = await open("./DraftProbe.tsx", { width: 1000, height: 800 });
  const editor = "id:message:editor";
  await app.paste(editor, { text: `${"\u4f60".repeat(21845)}x` });
  await app.type(editor, "y");
  await app.press("role:button[Send]");
  await app.waitFor("Error: Write a message of at most 64 KiB.");
  expect(app.storage().creations ?? "0").toBe("0");
  expect(app.storage()["sent-message"]).toBeUndefined();
});

for (const [place, row] of [
  ["a new conversation", undefined],
  ["a conversation", second],
] as const) {
  test(`why files were not attached to ${place} goes when it is closed or typed past`, async () => {
    const app = await open("./DraftProbe.tsx", { width: 1000, height: 800 });
    if (row) await app.press(row);
    const editor = row ? conversationEditor : "id:message:editor";
    const said = "Attach at most 16 files.";
    const many = { files: Array.from({ length: 17 }, () => "bench/pixel.png") };
    await app.waitFor(editor);
    await app.type(editor, "Synthetic draft");
    await app.paste(editor, many);
    await app.waitFor(said);
    await app.press("role:button[Dismiss]");
    await app.waitFor(said, { state: "gone" });
    await app.paste(editor, many);
    await app.waitFor(said);
    await app.type(editor, "Synthetic draft, longer");
    await app.waitFor(said, { state: "gone" });
  });
}
