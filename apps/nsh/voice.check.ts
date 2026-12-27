import { expect, open, test } from "nsh/test";
import fixture from "./node.json";

const capture = false;
test("Network dictation uses synthetic PCM and final Node words", async () => {
  const app = await open("../NodeProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1100,
    height: 760,
    colorScheme: "light",
  });
  const state = () => JSON.parse(app.storage().client);
  await app.waitUntil(() => state().phase === "unpaired");
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  await app.press("role:button[Settings]");
  await app.press("role:button[Speech recognition]");
  if (capture) await app.screenshot(".nsh/voice-off.png");
  await app.press("id:voice-engine-ws");
  await app.type("id:voice-addresses", fixture.voice);
  await app.press("id:voice-save");
  await app.waitUntil(() => !!state().voice);
  if (capture) await app.screenshot(".nsh/voice-settings.png");
  await app.press("role:button[New conversation] >> nth=0");
  await app.type("id:message:editor", "say Synthetic conversation ready.");
  await app.press("id:message:submit");
  await app.waitUntil(() => !!state().selected);
  await app.press("label:Voice input");
  await app.waitFor("role:button[Done]");
  if (capture) await app.screenshot(".nsh/voice-recording.png");
  await app.press("role:button[Done]");
  await app.waitUntil(() =>
    (app.value("id:message:editor") ?? "").includes("Synthetic dictated words"),
  );
  await app.press("id:message:submit");
  await app.waitUntil(() =>
    state().items.some(
      (i: { kind: string; text: string }) =>
        i.kind === "user" && i.text.trim() === "Synthetic dictated words",
    ),
  );
  expect(app.storage()["microphone-stopped"]).toBe("true");
}, 45000);
