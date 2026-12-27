import { expect, open, test } from "nsh/test";
import fixture from "../.nsh/node.json";

test("browser panel keeps the conversation while Node pages split and resume", async () => {
  const app = await open("../ParityProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1440,
    height: 900,
    colorScheme: "light",
  });
  const state = () => JSON.parse(app.storage().client || "{}");
  const browser = () => JSON.parse(app.storage()["browser-state"] || "{}");
  await app.waitUntil(() => state().phase === "unpaired");
  await app.type("id:pair-link", fixture.invite);
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  await app.press("role:button[New conversation] >> nth=0");
  await app.type("id:message:editor", "say Synthetic conversation ready.");
  await app.press("id:message:submit");
  await app.waitUntil(() => !!state().selected);
  const selected = state().selected;
  for (const theme of ["light", "dark"] as const) {
    await app.setColorScheme(theme);
    await app.press("id:browser-panel");
    await app.keyboard.press("mod+shift+4");
    await app.waitUntil(() => browser().frames > 0, { timeout: 20000 });
    await app.wait(300);
    expect(browser().errors).toEqual([]);
    expect(browser().error).toBe("");
    await app.screenshot(`.nsh/parity/panel-${theme}-single.png`);
    await app.press("role:button[Expand panel] >> nth=0");
    await app.screenshot(`.nsh/parity/panel-${theme}-expanded.png`);
    await app.press("role:button[Restore panel] >> nth=0");
    await app.keyboard.press("mod+shift+5");
    try {
      await app.waitUntil(() => browser().frames > 1 && browser().panes === 2, { timeout: 20000 });
    } catch {
      throw new Error(
        `Split state: ${JSON.stringify(browser())}; fixture: ${app.storage()["browser-error"] ?? ""}`,
      );
    }
    await app.screenshot(`.nsh/parity/panel-${theme}-split.png`);
    await app.press("role:button[Expand panel] >> nth=0");
    await app.screenshot(`.nsh/parity/panel-${theme}-split-expanded.png`);
    await app.press("role:button[Restore panel] >> nth=0");
    expect(browser().errors).toEqual([]);
    expect(browser().error).toBe("");
    expect(state().selected).toBe(selected);
    await app.press("id:browser-panel");
    expect(browser().errors).toEqual([]);
    expect(browser().error).toBe("");
    expect(state().selected).toBe(selected);
  }
}, 90000);
