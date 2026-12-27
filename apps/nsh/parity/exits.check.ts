import { open, test } from "nsh/test";
import fixture from "../.nsh/node.json";

test("Exit participation follows the synthetic Node and both management pages open", async () => {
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
  const exits = () => JSON.parse(app.storage().exits || "{}");
  await app.press("id:machine-page");
  await app.waitUntil(() => exits().off !== undefined);
  const initial = exits().off;
  await app.press("label:Exits");
  await app.waitUntil(() => exits().off !== initial && !exits().pending);
  await app.press("label:Exits");
  await app.waitUntil(() => exits().off === initial && !exits().pending);
  for (const theme of ["light", "dark"] as const) {
    await app.setColorScheme(theme);
    await app.screenshot(`.nsh/parity/native-${theme}-lending.png`);
  }
  await app.press("role:button[Settings]");
  await app.press("Exits");
  for (const theme of ["light", "dark"] as const) {
    await app.setColorScheme(theme);
    await app.screenshot(`.nsh/parity/native-${theme}-exits.png`);
  }
}, 60000);
