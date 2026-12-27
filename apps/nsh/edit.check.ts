import { expect, open, test } from "nsh/test";

const capture = false;
test("editing rewinds before sending and forking creates a separate recorded session", async () => {
  const app = await open("../NodeProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1100,
    height: 760,
  });
  const state = () => JSON.parse(app.storage().client);
  await app.waitUntil(() => state().phase === "unpaired");
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  await app.keyboard.press("mod+shift+8");
  await app.waitUntil(() => !!state().selected);
  await app.type("id:message:editor", "say Original");
  await app.press("id:message:submit");
  await app.waitUntil(
    () =>
      state().sessions[0].state === 1 &&
      state().items.some((i: { text: string }) => i.text === "Original"),
  );
  await app.type("id:message:editor", "say Preserved draft");
  await app.press("label:Edit from here");
  await app.press("Cancel edit");
  await app.press("id:message:submit");
  await app.waitUntil(
    () =>
      state().sessions[0].state === 1 &&
      state().items.some((i: { text: string }) => i.text === "Preserved draft"),
  );
  await app.press("label:Edit from here >> nth=0");
  await app.type("id:message:editor", " edited");
  if (capture) await app.screenshot(".nsh/edit-draft.png");
  await app.press("id:message:submit");
  await app.waitUntil(
    () =>
      state().sessions[0].state === 1 &&
      state().items.some((i: { text: string }) => i.text === "Original edited"),
  );
  expect(state().items.some((i: { text: string }) => i.text === "Preserved draft")).toBe(false);
  const original = state().selected;
  if (capture) await app.screenshot(".nsh/reply-footer.png");
  await app.press("label:More reply actions >> nth=0");
  await app.press("Fork from here");
  await app.waitUntil(() => state().sessions.length === 2 && state().selected !== original);
  const forked = state().selected;
  await app.type("id:message:editor", "say Forked");
  await app.press("id:message:submit");
  await app.waitUntil(() =>
    state().sessions.some(
      (s: { id: string; native: string; state: number }) =>
        s.id === forked && !!s.native && s.state === 1,
    ),
  );
  await app.press(
    `role:button[${state().sessions.find((s: { id: string }) => s.id === forked).title}] >> nth=1`,
  );
  await app.press(
    `label:More for ${state().sessions.find((s: { id: string }) => s.id === forked).title} >> nth=0`,
  );
  if (capture) await app.screenshot(".nsh/sidebar-menu.png");
  await app.press("Copy path");
  expect(app.clipboard()).toBe(state().sessions.find((s: { id: string }) => s.id === forked).cwd);
  await app.press("label:Conversation actions");
  await app.press("Copy session ID");
  expect(app.clipboard()).toBe(
    state().sessions.find((s: { id: string }) => s.id === forked).native,
  );
  await app.press("label:Conversation actions");
  await app.press("Rename");
  await app.type("id:conversation-title", " renamed");
  await app.press("role:button[Rename]");
  await app.waitUntil(() =>
    state().sessions.some(
      (s: { id: string; title: string }) => s.id === forked && s.title.endsWith(" renamed"),
    ),
  );
  if (capture) await app.screenshot(".nsh/conversation-renamed.png");
  await app.press("label:Conversation actions");
  await app.press("Archive");
  await app.waitUntil(() => state().selected === "" && !state().order.includes(forked));
}, 30000);
