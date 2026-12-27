// Per-step iOS smoke with a screenshot after every step, so one run shows how
// far the phone gets. Connect and Send are pressed with the keyboard up, where
// a scroll view can take the first tap. test-node.sh runs it for
// VANDRA_NSH_PHONE_SMOKE=1.
import { expect, open, test } from "nsh/test";

test("phone smoke: type, send, read the reply, dictate, attach", async () => {
  const app = await open("../NodeProbe.tsx", { network: "live", platform: "ios" });
  const state = () => JSON.parse(app.storage().client);
  const results: string[] = [];
  let n = 0;
  const shot = async (name: string) => {
    n += 1;
    try {
      await app.screenshot(`.nsh/smoke-${String(n).padStart(2, "0")}-${name}.png`);
    } catch (cause) {
      console.log(`SMOKE screenshot ${name} failed: ${cause}`);
    }
  };
  const step = async (name: string, run: () => Promise<void>, fatal = true) => {
    try {
      await run();
      results.push(`PASS ${name}`);
      console.log(`SMOKE PASS ${name}`);
      await shot(name);
    } catch (cause) {
      results.push(`FAIL ${name}: ${String(cause).slice(0, 600)}`);
      console.log(`SMOKE FAIL ${name}: ${String(cause).slice(0, 1200)}`);
      console.log(`SMOKE CREATION ${app.storage().creation ?? ""}`);
      for (const key of ["upload-error", "download-error", "settings-error"])
        if (app.storage()[key]) console.log(`SMOKE ${key} ${app.storage()[key]}`);
      await shot(`${name}-FAIL`);
      if (fatal) throw new Error(results.join("\n"));
    }
  };
  const onScreen = (text: string) => app.texts().some((s: string) => s.includes(text));
  const agentSaid = (text: string) =>
    state().items.some(
      (i: { kind: string; text: string }) => i.kind === "agent" && i.text === text,
    );

  // On screen whole, not in the prompt that asked for it.
  const replied = async (text: string) => {
    await app.waitUntil(() => agentSaid(text), { timeout: 15000 });
    await app.waitUntil(() => state().sessions[0].state === 1, { timeout: 15000 });
    await app.waitUntil(() => app.texts().includes(text), { timeout: 5000 });
  };
  const pressWithKeyboard = async (selector: string) => {
    const up = () => Number(app.storage().keyboard) > 0;
    await app.waitUntil(up, { timeout: 8000 });
    await app.wait(700);
    expect(up()).toBe(true);
    await app.press(selector);
  };

  await step("launch", async () => {
    await app.waitUntil(() => state().phase === "unpaired", { timeout: 20000 });
  });
  await step("connect", async () => {
    await app.press("id:pair-link");
    await pressWithKeyboard("id:pair");
    await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 20000 });
    expect(state().agents[0].id).toBe("fake");
  });
  await step("type-first-message", async () => {
    await app.type("id:message:editor", "say Synthetic conversation ready.");
    expect(onScreen("Starting…")).toBe(false);
  });
  await step("send-first-message", async () => {
    await pressWithKeyboard("id:message:submit");
    await app.waitUntil(() => !!state().selected && state().sessions.length === 1, {
      timeout: 15000,
    });
  });
  await step("reply-on-screen", () => replied("Synthetic conversation ready."), false);
  await step(
    "send-in-conversation",
    async () => {
      await app.type("id:message:editor", "say Typed in the conversation.");
      await pressWithKeyboard("id:message:submit");
      await replied("Typed in the conversation.");
    },
    false,
  );
  await step(
    "attachment",
    async () => {
      await app.waitUntil(() => state().sessions[0].state === 1, { timeout: 15000 });
      await app.keyboard.press("mod+shift+5");
      await app.waitUntil(
        () =>
          (Object.values(state().attachments).flat() as { name: string }[]).some(
            (f) => f.name === "synthetic.txt",
          ) && state().sessions[0].state === 1,
        { timeout: 15000 },
      );
      await app.keyboard.press("mod+shift+d");
      await app.waitUntil(
        () =>
          state().items.some((i: { tool: string }) => i.tool === "show_files") &&
          state().sessions[0].state === 1,
        { timeout: 15000 },
      );
      await app.keyboard.press("mod+shift+3");
      await app.waitUntil(() => !!app.storage().download || !!app.storage()["download-error"], {
        timeout: 15000,
      });
      if (app.storage()["download-error"]) throw new Error(app.storage()["download-error"]);
      expect(app.storage().download).toBe("Synthetic attachment bytes.");
    },
    false,
  );
  await step(
    "session-list",
    async () => {
      await app.press("label:Toggle Sidebar");
      await app.wait(800);
      await app.waitUntil(() => onScreen(state().sessions[0].title), { timeout: 10000 });
    },
    false,
  );
  // Last: the simulator asks for the microphone and nobody answers, so the
  // system's prompt stays over the app and takes its keys.
  await step(
    "dictation-falls-back-to-text",
    async () => {
      await app.press("id:message:editor");
      await pressWithKeyboard("id:message:microphone");
      await app.waitUntil(() => onScreen("Starting…"), { timeout: 5000 });
      await app.waitUntil(() => !onScreen("Starting…"), { timeout: 45000 });
      await app.type("id:message:editor", "say Typed after dictation.");
      await app.press("id:message:submit");
      await replied("Typed after dictation.");
    },
    false,
  );
  console.log(`SMOKE SUMMARY\n${results.join("\n")}`);
  expect(results.filter((r) => r.startsWith("FAIL"))).toEqual([]);
}, 300000);
