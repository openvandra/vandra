import { expect, open, test } from "nsh/test";
import fixture from "../.nsh/node.json";

test("image workspace parity", async () => {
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
  await app.keyboard.press("mod+shift+1");
  await app.waitUntil(() => app.storage().seeded === "true" || !!app.storage()["seed-error"], {
    timeout: 60000,
  });
  if (app.storage()["seed-error"]) throw new Error(app.storage()["seed-error"]);
  const row = state().sessions.find((r: { title: string }) => r.title === "Images");
  await app.press(`id:sidebar-row:${row.id} >> role:button >> nth=0`);
  await app.waitUntil(() => state().selected === row.id);
  await app.waitFor("role:button[Image] >> nth=0");
  await app.type("id:message:editor", "Synthetic retained draft");
  for (const theme of ["light", "dark"] as const) {
    await app.setColorScheme(theme);
    await app.press("role:button[Image] >> nth=0");
    await app.wait(500);
    await app.screenshot(`.nsh/parity/native-${theme}-image-viewer.png`);
    expect(state().selected).toBe(row.id);
    await app.press("id:media-zoom");
    await app.press("role:menuitem[Zoom in]");
    await app.press("role:button[Image] >> nth=0");
  }
}, 90000);
