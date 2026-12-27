import { expect, open, test } from "nsh/test";
import fixture from "../.nsh/node.json";

test("home and new draft create and send on the synthetic Node", async () => {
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
  for (const theme of ["light", "dark"] as const) {
    await app.setColorScheme(theme);
    await app.screenshot(`.nsh/parity/native-${theme}-home-live.png`);
  }
  await app.type("id:message:editor", "say Home created this conversation.");
  await app.press("id:message:submit");
  await app.waitUntil(
    () =>
      state().selected &&
      state().items.some(
        (item: { text: string }) => item.text === "Home created this conversation.",
      ),
    { timeout: 15000 },
  );
  const first = state().selected;
  await app.press("role:button[New conversation] >> nth=0");
  for (const theme of ["light", "dark"] as const) {
    await app.setColorScheme(theme);
    await app.screenshot(`.nsh/parity/native-${theme}-new-live.png`);
  }
  await app.type("id:message:editor", "say New created this conversation.");
  await app.press("id:message:submit");
  await app.waitUntil(
    () =>
      state().selected &&
      state().selected !== first &&
      state().items.some(
        (item: { text: string }) => item.text === "New created this conversation.",
      ),
    { timeout: 15000 },
  );
  expect(state().sessions.length).toBe(2);
}, 60000);
