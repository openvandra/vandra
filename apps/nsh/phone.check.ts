import { expect, open, test } from "nsh/test";

// test-node.sh names the phone it runs on.
const platform = "macos" as "macos" | "ios" | "android";

test("phone pairs, streams and stops a synthetic session", async () => {
  const app = await open("../NodeProbe.tsx", {
    network: "live",
    platform,
  });
  const state = () => JSON.parse(app.storage().client);
  await app.waitUntil(() => state().phase === "unpaired");
  await app.screenshot(".nsh/phone-pair.png");
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  expect(state().agents[0].id).toBe("fake");
  await app.screenshot(".nsh/phone-connected.png");
  await app.screenshot(".nsh/phone-new-conversation.png");
  await app.type("id:message:editor", "say Synthetic conversation ready.");
  await app.press("id:message:submit");
  await app.waitUntil(() => !!state().selected && state().sessions.length === 1);
  await app.press("label:Options");
  await app.press("Permissions");
  await app.press("Full access");
  await app.waitUntil(() => state().sessions[0].permission === "full");
  const reply = "Streaming through the phone. ".repeat(8).trim();
  await app.paste("id:message:editor", { text: `say ${reply}` });
  await app.press("id:message:submit");
  await app.waitUntil(
    () =>
      state().items.some(
        (i: { kind: string; text: string }) =>
          i.kind === "agent" && i.text.length > 0 && i.text.length < reply.length,
      ),
    { timeout: 15000 },
  );
  await app.screenshot(".nsh/phone-streaming.png");
  await app.waitUntil(
    () =>
      state().items.some(
        (i: { kind: string; text: string }) => i.kind === "agent" && i.text === reply,
      ),
    { timeout: 15000 },
  );
  await app.waitUntil(() => state().sessions[0].state === 1);
  await app.paste("id:message:editor", { text: "wait" });
  await app.press("id:message:submit");
  await app.waitUntil(() => state().sessions[0].state === 2);
  await app.press("label:Stop");
  await app.waitUntil(() => state().sessions[0].state === 1, { timeout: 15000 });
  await app.screenshot(".nsh/phone-stopped.png");
  await app.paste("id:message:editor", { text: "ask synthetic approval" });
  await app.press("id:message:submit");
  await app.waitUntil(() => state().requests.length === 1);
  await app.screenshot(".nsh/phone-approval.png");
  await app.press("id:answer-allow");
  await app.waitUntil(() => state().requests.length === 0 && state().sessions[0].state === 1);
  expect(state().items.some((item: { kind: string }) => item.kind === "toolResult")).toBe(true);
  await app.paste("id:message:editor", { text: "ask synthetic rejection" });
  await app.press("id:message:submit");
  await app.waitUntil(() => state().requests.length === 1);
  await app.press("id:answer-deny");
  await app.waitUntil(() => state().requests.length === 0 && state().sessions[0].state === 1);
  expect(state().items.some((item: { text: string }) => item.text.endsWith("Denied."))).toBe(true);
  await app.paste("id:message:editor", { text: "questions" });
  await app.press("id:message:submit");
  await app.waitUntil(() => state().requests.some((r: { kind: string }) => r.kind === "questions"));
  await app.screenshot(".nsh/phone-questions.png");
  await app.press("id:question-db-SQLite");
  await app.wait(500);
  await app.press("id:question-extras-Docs");
  await app.press("role:button[Send answers]");
  await app.waitUntil(
    () =>
      state().requests.length === 0 &&
      state().items.some((i: { text: string }) =>
        i.text.endsWith("Answered db=SQLite, extras=Docs."),
      ),
    { timeout: 15000 },
  );
  await app.paste("id:message:editor", { text: "questions" });
  await app.press("id:message:submit");
  await app.waitUntil(() => state().requests.length === 1);
  await app.press("role:button[Decline to answer]");
  await app.waitUntil(
    () =>
      state().requests.length === 0 &&
      state().items.some((i: { text: string }) => i.text.endsWith("Declined.")),
    { timeout: 15000 },
  );
  await app.paste("id:message:editor", { text: "shot" });
  await app.press("id:message:submit");
  await app.waitUntil(
    () => Object.keys(state().media).length > 0 && state().sessions[0].state === 1,
    { timeout: 15000 },
  );
  const screenshotCall = state().items.find((item: { tool: string }) => item.tool === "screenshot");
  await app.press(`id:${screenshotCall.id}:work`);
  await app.press(`id:${screenshotCall.id}`);
  // A picture near the page loads by itself.
  await app.waitFor("role:button[Image] >> nth=0", { timeout: 15000 });
  await app.wait(800);
  await app.screenshot(".nsh/phone-media.png");
  const selected = state().selected;
  await app.press("label:Toggle Sidebar");
  await app.press("label:Search");
  const found = `role:option[${state().sessions[0].title}]`;
  await app.waitFor(found);
  await app.screenshot(".nsh/phone-search.png");
  await app.press(found);
  await app.waitFor(found, { state: "gone" });
  // A way round a known fault: the sidebar stays open behind the search, over
  // the conversation just chosen, until one is pressed in it.
  await app.press(`role:button[${state().sessions[0].title}] >> nth=1`);
  await app.waitUntil(() => state().selected === selected && state().items.length > 0);
  // Opening it left the editor without the focus, which a paste needs on Android.
  await app.type("id:message:editor", "say Reopened on the phone.");
  await app.press("id:message:submit");
  await app.waitUntil(
    () => state().items.some((item: { text: string }) => item.text === "Reopened on the phone."),
    { timeout: 15000 },
  );
  await app.screenshot(".nsh/phone-reopened.png");
}, 90000);

// By the probe's shortcuts, which stop arriving once an editor has had the
// keyboard: so in a test of its own, which types nothing.
test("phone sends and downloads a file, resumes and forgets its Node", async () => {
  const app = await open("../NodeProbe.tsx", {
    network: "live",
    platform,
  });
  const state = () => JSON.parse(app.storage().client);
  const idle = () =>
    state().sessions.find((s: { id: string }) => s.id === state().selected)?.state === 1;
  // On Android a test's shortcuts never arrive, typed in or not. A message
  // there asks the probe for the same action: see key-probe.ts.
  const press = async (key: string) => {
    if (platform !== "android") return app.keyboard.press(`mod+shift+${key}`);
    await app.type("id:message:editor", `say Key ${key}.`);
    await app.press("id:message:submit");
    await app.waitUntil(() => app.storage()["key-answered"] === key, { timeout: 15000 });
  };
  await app.waitUntil(() => state().phase === "unpaired" || state().connected, { timeout: 15000 });
  if (!state().connected) await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  if (platform === "android") {
    // The first message makes the conversation there, as nothing asks before it.
    // The client is connected a moment before the page for pairing goes.
    await app.waitFor("id:message:editor");
    await app.type("id:message:editor", "say Begin.");
    await app.press("id:message:submit");
  } else await press("8");
  await app.waitUntil(() => !!state().selected && idle(), { timeout: 15000 });
  const selected = state().selected;
  await press("5");
  await app.waitUntil(
    () =>
      (Object.values(state().attachments).flat() as { name: string }[]).some(
        (f) => f.name === "synthetic.txt",
      ) && idle(),
    { timeout: 15000 },
  );
  await press("6");
  await app.waitUntil(
    () => state().connected && state().selected === selected && state().items.length > 0,
    { timeout: 15000 },
  );
  await press("d");
  await app.waitUntil(
    () => state().items.some((i: { tool: string }) => i.tool === "show_files") && idle(),
    { timeout: 15000 },
  );
  await press("3");
  await app.waitUntil(() => !!app.storage().download || !!app.storage()["download-error"], {
    timeout: 15000,
  });
  if (app.storage()["download-error"]) throw new Error(app.storage()["download-error"]);
  expect(app.storage().download).toBe("Synthetic attachment bytes.");
  await press("0");
  await app.waitUntil(() => state().phase === "unpaired");
}, 120000);
