import { expect, open, test } from "nsh/test";

test("a new native process restores Keychain pairing and can forget it", async () => {
  const app = await open("../NodeProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1100,
    height: 760,
  });
  const state = () => JSON.parse(app.storage().client);
  await app.waitUntil(() => state().connected && state().sessions.length === 3, { timeout: 15000 });
  expect(state().phase).toBe("paired");
  expect(state().code).toBe("");
  await app.press("role:button[New conversation] >> nth=1");
  await app.waitUntil(() => !!state().selected);
  await app.type("id:message:editor", "say The restored identity sent this.");
  await app.press("id:message:submit");
  await app.waitUntil(
    () =>
      state().items.some(
        (i: { kind: string; text: string }) =>
          i.kind === "agent" && i.text === "The restored identity sent this.",
      ),
    { timeout: 15000 },
  );
  await app.press("role:button[Settings]");
  await app.press("id:forget-pairing");
  await app.press("id:forget-pairing-confirm");
  await app.waitUntil(() => state().phase === "unpaired");
  expect(state().sessions).toEqual([]);
});
