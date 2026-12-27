import { expect, open, test } from "nsh/test";

const capture = false;
test("running conversations accept a queued follow-up and retain a separate stop action", async () => {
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
  await app.type("id:message:editor", "wait");
  await app.press("id:message:submit");
  await app.waitUntil(() => state().sessions[0].state === 2);
  await app.type("id:message:editor", "say Synthetic queued follow-up");
  if (capture) await app.screenshot(".nsh/queued-composer.png");
  await app.press("id:message:submit");
  await app.waitUntil(() => state().queued === 1);
  await app.press("label:Stop");
  await app.waitUntil(() => state().sessions[0].state === 1, { timeout: 15000 });
  expect(state().queued).toBe(1);
  if (capture) await app.screenshot(".nsh/queue-paused.png");
  await app.press("role:button[Manage queue]");
  await app.press("label:Edit >> nth=0");
  await app.type("id:queue:edit", " edited");
  await app.press("Save");
  await app.waitUntil(() => state().queueEntries[0].text.endsWith(" edited"));
  await app.keyboard.press("escape");
  await app.press("label:Send now");
  await app.waitUntil(
    () =>
      state().items.some(
        (item: { text: string }) => item.text === "Synthetic queued follow-up edited",
      ),
    { timeout: 15000 },
  );
  await app.waitUntil(() => state().queued === 0);
  expect(state().sessions.length).toBe(1);
}, 30000);
