import { expect, open, test } from "nsh/test";

const capture = false;

test("native session-start approval creates a child and cancellation creates none", async () => {
  const app = await open("../NodeProbe.tsx", { platform: "ios", network: "live" });
  const state = () => JSON.parse(app.storage().client);
  await app.waitUntil(() => state().phase === "unpaired");
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  await app.keyboard.press("mod+shift+8");
  await app.waitUntil(() => !!state().selected);
  const send = async (text: string) => {
    await app.paste("id:message:editor", { text });
    await app.press("id:message:submit");
  };
  await send(
    'call session_start {"prompt":"say Synthetic child reply","title":"Synthetic child","agent":"fake","wait_seconds":0}',
  );
  await app.waitUntil(() => state().requests.some((r: { kind: string }) => r.kind === "start"), {
    timeout: 15000,
  });
  expect(state().sessions.length).toBe(1);
  if (capture) await app.screenshot(".nsh/start-request.png");
  await app.press("role:button[Edit]");
  await app.paste("id:start-title", { text: " reviewed" });
  await app.press("role:button[Done]");
  await app.press("id:start-permission");
  await app.press("Full access");
  await app.press("id:start-approve");
  await app.waitUntil(
    () =>
      state().sessions.length === 2 &&
      state().sessions.every((s: { state: number }) => s.state === 1),
    { timeout: 15000 },
  );
  expect(
    state().sessions.some(
      (session: { title: string }) => session.title === "Synthetic child reviewed",
    ),
  ).toBe(true);
  expect(
    state().sessions.find((s: { title: string }) => s.title === "Synthetic child reviewed")
      ?.permission,
  ).toBe("full");
  await send(
    'call session_start {"prompt":"say Do not run","title":"Cancelled child","agent":"fake","wait_seconds":0}',
  );
  await app.waitUntil(() => state().requests.some((r: { kind: string }) => r.kind === "start"), {
    timeout: 15000,
  });
  await app.press("id:start-cancel");
  await app.waitUntil(
    () =>
      state().sessions.every((s: { state: number }) => s.state === 1) &&
      state().requests.length === 0,
    { timeout: 15000 },
  );
  expect(state().sessions.length).toBe(2);
});
