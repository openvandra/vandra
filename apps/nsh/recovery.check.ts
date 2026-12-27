import { expect, open, test } from "nsh/test";

const capture = false;
test("retry and takeover follow synthetic agent state", async () => {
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
  const send = async (text: string) => {
    await app.type("id:message:editor", text);
    await app.press("id:message:submit");
  };
  await send("synthetic temporary failure");
  await app.waitUntil(() => !!state().sessions[0].retry);
  if (capture) await app.screenshot(".nsh/retry-pending.png");
  await app.press("role:button[Cancel retry]");
  await app.waitUntil(() => !state().sessions[0].retry);
  await send("synthetic temporary failure");
  await app.waitUntil(() => !!state().sessions[0].retry);
  await app.press("role:button[Retry now]");
  await app.waitUntil(() => !state().sessions[0].retry && state().sessions[0].state === 1, {
    timeout: 15000,
  });
  expect(state().items.some((item: { text: string }) => item.text.includes("vandra-retry"))).toBe(
    true,
  );
  await send("synthetic outside");
  await app.waitUntil(() => state().sessions[0].elsewhere, { timeout: 10000 });
  if (capture) await app.screenshot(".nsh/takeover-pending.png");
  await app.press("role:button[Take over]");
  await app.waitUntil(() => !state().sessions[0].elsewhere);
  await send("say Recovered conversation");
  await app.waitUntil(() =>
    state().items.some((item: { text: string }) => item.text === "Recovered conversation"),
  );
}, 60000);
