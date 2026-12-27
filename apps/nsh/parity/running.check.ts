import { expect, open, test } from "nsh/test";
import fixture from "../.nsh/node.json";

test("running turn before the first agent item", async () => {
  const app = await open("../ParityProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1440,
    height: 900,
  });
  const state = () => JSON.parse(app.storage().client || "{}");
  await app.waitUntil(() => state().phase === "unpaired");
  await app.type("id:pair-link", fixture.invite);
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  await app.type("id:message:editor", "wait");
  await app.press("id:message:submit");
  await app.waitUntil(
    () =>
      state().selected &&
      state().sessions.find((row: { id: string }) => row.id === state().selected)?.state === 2,
    { timeout: 15000 },
  );
  await app.waitUntil(() =>
    state().turnPrompts.some((turn: { prompt: string }) => turn.prompt === "wait"),
  );
  expect(state().items.some((item: { kind: string }) => item.kind === "agent")).toBe(false);
  for (const theme of ["light", "dark"] as const) {
    await app.setColorScheme(theme);
    await app.wait(500);
    await app.screenshot(`.nsh/parity/native-${theme}-before-agent.png`);
  }
}, 60000);
