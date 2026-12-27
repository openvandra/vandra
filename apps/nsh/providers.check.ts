import { expect, open, test } from "nsh/test";
import fixture from "./node.json";

const capture = false;
test("provider edits and deletion follow the isolated Node", async () => {
  const app = await open("../NodeProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1100,
    height: 1000,
  });
  const state = () => JSON.parse(app.storage().client);
  await app.waitUntil(() => state().phase === "unpaired");
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  await app.press("role:button[Settings]");
  await app.press("id:providers-page");
  await app.press("role:button[Compatible endpoint]");
  await app.type("id:provider-name", "Synthetic endpoint");
  await app.type("id:provider-url", fixture.provider);
  await app.press("role:switch[Takes no key]");
  await app.press("role:button[Fetch]");
  await app.press("role:switch[synthetic-model · openai.responses]");
  await app.type("id:provider-add-model", "synthetic-enter");
  await app.keyboard.press("Enter");
  await app.type("id:provider-add-model", "synthetic-blur");
  await app.keyboard.press("Tab");
  await app.press("id:provider-save");
  await app.waitUntil(() =>
    state().providers.some((p: { name: string }) => p.name === "Synthetic endpoint"),
  );
  expect(state().providers[0].noKey).toBe(true);
  expect(state().providers[0].models["openai.responses"].ids.toSorted()).toEqual([
    "synthetic-blur",
    "synthetic-enter",
    "synthetic-model",
  ]);
  if (capture) await app.screenshot(".nsh/providers-created.png");
  await app.scroll("id:provider-name", -1000);
  await app.type("id:provider-name", " ");
  await app.keyboard.press("mod+a");
  await app.type("id:provider-name", "Renamed endpoint");
  await app.keyboard.press("mod+shift+u");
  await app.press("id:provider-save");
  await app.waitUntil(() => state().providers[0]?.name === "Renamed endpoint");
  await app.waitUntil(() =>
    Object.values(state().providerCommands).some(
      (c: unknown) => (c as { phase: string }).phase === "uncertain",
    ),
  );
  if (capture) await app.screenshot(".nsh/providers-uncertain.png");
  await app.press("role:button[Check again]");
  await app.waitUntil(() =>
    Object.values(state().providerCommands).every(
      (c: unknown) => (c as { phase: string }).phase === "accepted",
    ),
  );
  await app.press("role:button[Delete]");
  if (capture) await app.screenshot(".nsh/providers-delete.png");
  await app.press("role:alertdialog >> role:button[Delete]");
  await app.waitUntil(() => state().providers.length === 0);
}, 45000);
