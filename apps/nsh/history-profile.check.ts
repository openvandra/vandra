import { expect, open, test } from "nsh/test";

test("profiles four sixteen-tool batches against the synthetic Node", async () => {
  const app = await open("../NodeProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1100,
    height: 760,
  });
  const state = () => JSON.parse(app.storage().client);
  await app.waitUntil(() => state().phase === "unpaired");
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0);
  await app.press("role:button[New conversation] >> nth=0");
  for (let batch = 0; batch < 4; batch++) {
    const prompt = `steps ${Array.from({ length: 16 }, (_, i) => `synthetic-${batch}-${i}`).join("; ")}`;
    await app.type("id:message:editor", prompt);
    await app.keyboard.press("mod+shift+1");
    const start = performance.now();
    await app.press("id:message:submit");
    const submitMs = performance.now() - start;
    await app.waitUntil(
      () =>
        state().sessions[0].state === 1 &&
        state().items.some((i: { text: string }) => i.text === `You said: ${prompt}`),
      { timeout: 30000 },
    );
    const recordedMs = performance.now() - start;
    await app.keyboard.press("mod+shift+2");
    const settledMs = performance.now() - start;
    console.log(
      `PROFILE ${JSON.stringify({ batch: batch + 1, submitMs, recordedMs, settledMs, nativeSettleMs: settledMs - recordedMs, stages: JSON.parse(app.storage().profile) })}`,
    );
    expect(state().unsent.length).toBe(0);
  }
}, 150000);
