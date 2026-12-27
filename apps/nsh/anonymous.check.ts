import { expect, open, test } from "nsh/test";

const capture = false;
test("anonymous guests open a synthetic share, send and restore their separate identity", async () => {
  const app = await open("../AnonymousProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1100,
    height: 760,
  });
  const state = () => JSON.parse(app.storage()["anonymous-state"] || "{}");
  await app.waitUntil(
    () => !!app.storage()["anonymous-link"] || !!app.storage()["anonymous-setup-error"],
    { timeout: 20000 },
  );
  expect(app.storage()["anonymous-setup-error"]).toBeUndefined();
  await app.paste("id:anonymous-link", { text: app.storage()["anonymous-link"] });
  await app.type("id:anonymous-name", "Synthetic visitor");
  await app.press("id:anonymous-open");
  await app.waitUntil(
    () => !!state().connected && state().items?.includes("Anonymous shared history"),
    { timeout: 15000 },
  );
  expect(state().anonymous).toBe(true);
  await app.type("id:message:editor", "say Anonymous reply");
  await app.press("id:message:submit");
  await app.waitUntil(() => state().items?.includes("Anonymous reply"));
  if (capture) await app.screenshot(".nsh/anonymous-conversation.png");
  await app.press("id:anonymous-reopen");
  await app.press("id:anonymous-reopen");
  await app.press("role:button[Synthetic anonymous share]");
  await app.waitUntil(() => !!state().connected && state().items?.includes("Anonymous reply"));
  await app.press("Back to sharing");
  await app.press("Forget");
  await app.press("Forget saved share");
  await app.waitUntil(() => app.storage()["anonymous-saved"] === "0");
  if (capture) await app.screenshot(".nsh/anonymous-forgotten.png");
}, 60000);
