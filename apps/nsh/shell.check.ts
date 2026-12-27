import { expect, open, test } from "nsh/test";

const capture = false;

test("shell controls keep session settings authoritative and search opens a recorded conversation", async () => {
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
  await app.press("role:button[New conversation] >> nth=0");
  await app.keyboard.press("mod+shift+u");
  await app.type("id:message:editor", "say Synthetic conversation ready.");
  await app.press("id:message:submit");
  await app.waitUntil(
    () =>
      state().sessions.length === 1 &&
      JSON.parse(app.storage().creation || "{}").command?.phase === "uncertain",
  );
  if (capture) await app.screenshot(".nsh/creation-uncertain.png");
  await app.press("role:button[Check creation outcome]");
  await app.press("role:button[Open created conversation and check message outcome]");
  await app.waitUntil(() => !!state().selected);
  const id = state().selected;
  expect(state().sessions.length).toBe(1);
  await app.keyboard.press("mod+shift+m");
  await app.waitUntil(
    () => state().sessions.find((s: { id: string }) => s.id === id)?.model === "synthetic-model",
  );
  await app.keyboard.press("mod+shift+p");
  await app.waitUntil(
    () => state().sessions.find((s: { id: string }) => s.id === id)?.permission === "full",
  );
  await app.keyboard.press("mod+shift+i");
  await app.waitUntil(() => !!app.storage()["invalid-permission"]);
  expect(state().sessions.find((s: { id: string }) => s.id === id)?.permission).toBe("full");
  await app.type("id:message:editor", "say Shell controls reached the synthetic Node.");
  await app.press("id:message:submit");
  await app.waitUntil(() =>
    state().items.some(
      (i: { text: string }) => i.text === "Shell controls reached the synthetic Node.",
    ),
  );
  if (capture) await app.screenshot(".nsh/shell-conversation.png");
  await app.keyboard.press("mod+k");
  await app.type("label:Search projects and conversations, or type a path", "Shell controls");
  if (capture) await app.screenshot(".nsh/shell-search.png");
  await app.keyboard.press("escape");
  // The first Escape clears the query; the second closes the palette.
  await app.keyboard.press("escape");
  // Search every message: the palette hands what was typed to the search page,
  // which asks the Node and opens what it finds.
  await app.keyboard.press("mod+k");
  await app.type(
    "label:Search projects and conversations, or type a path",
    "reached the synthetic",
  );
  await app.press("text:Search all messages for “reached the synthetic”");
  await app.waitFor("id:search-query");
  await app.waitFor("text:Shell controls reached the synthetic Node.", { timeout: 10000 });
  if (capture) await app.screenshot(".nsh/search-messages.png");
  await app.press("text:Shell controls reached the synthetic Node.");
  await app.waitUntil(() => state().selected === id);
  await app.press("role:button[Settings]");
  await app.waitFor("id:settings-dark");
  await app.press("id:settings-dark");
  await app.waitUntil(
    () => JSON.parse(app.storage()["native-preferences"] || "{}").theme === "dark",
  );
  if (capture) await app.screenshot(".nsh/shell-settings.png");
  await app.press("id:forget-pairing");
  await app.press("id:forget-pairing-confirm");
  await app.waitUntil(() => state().phase === "unpaired");
  expect(state().sessions).toEqual([]);
}, 30000);
