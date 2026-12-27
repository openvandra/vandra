import { expect, open, test } from "nsh/test";

const capture = false;

test("pairs, lists, reopens and exchanges messages through the native composer", async () => {
  const app = await open("../NodeProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1100,
    height: 760,
  });
  const state = () => JSON.parse(app.storage().client);
  await app.waitUntil(() => state().phase === "unpaired");
  if (capture) await app.screenshot(".nsh/pairing.png");
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  expect(state().agents[0].id).toBe("fake");
  await app.press("role:button[Network]");
  await app.press("id:network-machine >> nth=0");
  if (capture) await app.screenshot(".nsh/machine-page.png");
  await app.press("role:button[Network]");
  if (capture) await app.screenshot(".nsh/network-page.png");
  await app.press("role:button[New conversation] >> nth=0");
  if (capture) await app.screenshot(".nsh/new-conversation.png");
  await app.type("id:message:editor", "say Hello from the local Node.");
  await app.press("id:message:submit");
  await app.waitUntil(
    () =>
      state().items.some(
        (i: { kind: string; text: string }) =>
          i.kind === "agent" && i.text === "Hello from the local Node.",
      ),
    { timeout: 15000 },
  );
  await app.waitUntil(() => state().sessions[0].state === 1);
  await app.press("role:button[New conversation] >> nth=0");
  await app.type("id:message:editor", "say A separate conversation.");
  await app.press("id:message:submit");
  await app.waitUntil(() => state().sessions.length === 2);
  const first = state().sessions.find((s: { id: string }) => s.id !== state().selected);
  await app.press(`role:button[${first.title}] >> nth=${1 + state().order.indexOf(first.id)}`);
  await app.waitUntil(
    () =>
      state().selected === first.id &&
      state().items.some(
        (i: { kind: string; text: string }) =>
          i.kind === "agent" && i.text === "Hello from the local Node.",
      ),
  );
  await app.type("id:message:editor", "say A second message reached the agent.");
  await app.press("id:message:submit");
  await app.waitUntil(
    () =>
      state().items.some(
        (i: { kind: string; text: string }) =>
          i.kind === "agent" && i.text === "A second message reached the agent.",
      ),
    { timeout: 15000 },
  );
  await app.waitUntil(
    () => state().sessions.find((s: { id: string }) => s.id === state().selected)?.state === 1,
  );
  expect(state().items.filter((i: { kind: string }) => i.kind === "user").length).toBe(2);
  await app.type("id:message:editor", "say Recovered after reconnect.");
  await app.keyboard.press("mod+shift+o");
  await app.waitUntil(() => !state().connected);
  // Held offline behind the probe barrier until assertions complete: no reconnect race.
  await app.press("id:message:submit");
  await app
    .waitUntil(() => app.texts().some((text) => text.includes("The Node is disconnected.")))
    .catch((cause) => {
      throw new Error(
        `offline submit notice never appeared (${cause}): connected=${state().connected} snapshotError=${JSON.stringify(state().error)}`,
      );
    });
  expect(state().connected).toBe(false);
  expect(
    state().items.some(
      (i: { kind: string; text: string }) => i.text === "say Recovered after reconnect.",
    ),
  ).toBe(false);
  expect(state().unsent.length).toBe(0);
  expect(await app.value("id:message:editor")).toBe("say Recovered after reconnect.");
  // Release the offline barrier, wait for reconnect, then submit once without retyping.
  await app.keyboard.press("mod+shift+k");
  await app.waitUntil(() => state().connected, { timeout: 20000 });
  await app.press("id:message:submit");
  await app.waitUntil(
    () =>
      state().connected &&
      state().items.some(
        (i: { kind: string; text: string }) =>
          i.kind === "agent" && i.text === "Recovered after reconnect.",
      ),
    { timeout: 20000 },
  );
  await app
    .waitUntil(() => state().unsent.length === 0)
    .catch((cause) => {
      throw new Error(
        `unsent never cleared (${cause}): unsent=${JSON.stringify(state().unsent)} connected=${state().connected} error=${JSON.stringify(state().error)}`,
      );
    });
  expect(
    state().items.filter(
      (i: { kind: string; text: string }) =>
        i.kind === "user" && i.text === "say Recovered after reconnect.",
    ).length,
  ).toBe(1);
  await app.keyboard.press("mod+shift+8");
  await app
    .waitUntil(() => state().sessions.length === 3 && state().selected !== first.id)
    .catch((cause) => {
      throw new Error(
        `third conversation never opened (${cause}): sessions=${state().sessions.length} selected=${state().selected} first=${first.id} error=${JSON.stringify(state().error)}`,
      );
    });
  await app.type("id:message:editor", "say Working in a project.");
  await app.press("id:message:submit");
  await app.waitUntil(() =>
    state().items.some((i: { text: string }) => i.text === "Working in a project."),
  );
  const idle = () =>
    state().sessions.find((s: { id: string }) => s.id === state().selected)?.state === 1;
  await app.waitUntil(idle);
  await app.type("id:message:editor", "ask synthetic approval");
  await app.press("id:message:submit");
  await app.waitUntil(() => state().requests.length === 1);
  if (capture) await app.screenshot(".nsh/approval.png");
  await app.press("id:answer-allow");
  await app.waitUntil(() => state().requests.length === 0 && idle());
  expect(state().items.some((i: { kind: string }) => i.kind === "toolResult")).toBe(true);
  if (capture) {
    const tool = state().items.find((i: { kind: string }) => i.kind === "toolCall");
    await app.press(`id:${tool.id}:work`);
    await app.press(`id:${tool.id}`);
    await app.screenshot(".nsh/tools.png");
    await app.press(`id:${tool.id}:work`);
  }
  await app.type("id:message:editor", "ask synthetic rejection");
  await app.press("id:message:submit");
  await app.waitUntil(() => state().requests.length === 1);
  await app.press("id:answer-deny");
  await app.waitUntil(() => state().requests.length === 0 && idle());
  expect(
    state().items.some(
      (i: { kind: string; text: string }) => i.kind === "agent" && i.text.endsWith("Denied."),
    ),
  ).toBe(true);
  for (let batch = 0; batch < 4; batch++) {
    await app.keyboard.press("mod+shift+1");
    const started = Date.now();
    const prompt = `steps ${Array.from({ length: 16 }, (_, i) => `synthetic-${batch}-${i}`).join("; ")}`;
    await app.type("id:message:editor", prompt);
    const typed = Date.now();
    await app.press("id:message:submit");
    const submitted = Date.now();
    console.log(`Batch ${batch + 1} input ${typed - started} submit ${submitted - typed}ms`);
    await app.waitUntil(
      () =>
        idle() &&
        state().items.some(
          (i: { kind: string; text: string }) =>
            i.kind === "agent" && i.text === `You said: ${prompt}`,
        ),
      { timeout: 30000 },
    );
    console.log(`History batch ${batch + 1}: ${Date.now() - started}ms`);
    await app.keyboard.press("mod+shift+2");
    console.log(`STAGES ${app.storage().profile}`);
  }
  await app.keyboard.press("mod+shift+7");
  await app.waitUntil(() => state().items.length >= 100, { timeout: 15000 });
  if (state().moreHistory) await app.press("id:older-messages");
  await app.waitUntil(() =>
    state().items.some((i: { text: string }) => i.text === "Working in a project."),
  );
  expect(state().items.length > 100).toBe(true);
  if (capture) {
    await app.screenshot(".nsh/milestone.png");
    await app.setViewport(800, 600);
    await app.wait(500);
    await app.screenshot(".nsh/compact.png");
    await app.press("label:Toggle Sidebar >> nth=0");
    await app.wait(300);
    await app.screenshot(".nsh/compact-navigation.png");
    const other = state().sessions.find((s: { id: string }) => s.id !== state().selected);
    await app.press(`role:button[${other.title}] >> nth=${1 + state().order.indexOf(other.id)}`);
    await app.waitUntil(() => state().selected === other.id, { timeout: 10000 });
  }
}, 90000);
