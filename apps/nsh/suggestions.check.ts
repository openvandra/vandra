import { expect, open, test } from "nsh/test";

const capture = false;
test("composer sends file paths, slash commands and conversation references", async () => {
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
  await app.type("id:message:editor", "@synthetic");
  await app.waitFor("role:option[synthetic.txt]");
  await app.press("role:option[synthetic.txt]");
  if (capture) await app.screenshot(".nsh/mention-file.png");
  await app.press("id:message:submit");
  await app.waitUntil(() =>
    state().items.some(
      (i: { kind: string; text: string }) =>
        i.kind === "user" && i.text.trim() === "@synthetic.txt",
    ),
  );
  await app.waitUntil(() => state().sessions[0].state === 1);
  await app.type("id:message:editor", "/har");
  if (capture) await app.screenshot(".nsh/slash-commands.png");
  await app.waitFor("role:option[harvest]");
  await app.press("role:option[harvest]");
  await app.press("id:message:submit");
  await app.waitUntil(() =>
    state().items.some((i: { kind: string; text: string }) => i.text.trim() === "/harvest"),
  );
  await app.waitUntil(() => state().sessions[0].state === 1);
  const first = state().selected;
  await app.press("role:button[New conversation] >> nth=0");
  await app.type("id:message:editor", "say Synthetic conversation ready.");
  await app.press("id:message:submit");
  await app.waitUntil(() => state().selected !== first);
  await app.type("id:message:editor", "@New");
  await app.press("role:option[New conversation]");
  await app.press("id:message:submit");
  await app.waitUntil(() =>
    state().items.some(
      (i: { kind: string; text: string }) => i.kind === "user" && i.text.includes("<vandra-ref"),
    ),
  );
  expect(state().items.some((i: { text: string }) => i.text.includes(`/sessions/${first}`))).toBe(
    true,
  );
}, 45000);
