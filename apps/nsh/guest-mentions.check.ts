import { expect, open, test } from "nsh/test";

const capture = false;
test("a managing guest submits a file mention through owner review", async () => {
  const app = await open("../GuestProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1100,
    height: 760,
  });
  const state = () => JSON.parse(app.storage().client);
  const guest = () => JSON.parse(app.storage().guest || "{}");
  await app.waitUntil(() => !!app.storage()["share-link"] || !!app.storage()["setup-error"], {
    timeout: 20000,
  });
  expect(app.storage()["setup-error"]).toBeUndefined();
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  await app.press("role:button[Sharing]");
  await app.press("role:button[Shared with me]");
  await app.press("role:button[Share link]");
  await app.paste("label:Share link", { text: app.storage()["share-link"] });
  await app.press("role:button[Open]");
  await app.press("role:button[Open] >> nth=1");
  await app.waitUntil(() => app.storage()["incoming-shares"] === "1", { timeout: 15000 });
  await app.press("Synthetic shared conversation");
  await app.waitUntil(() => guest().items?.includes("Synthetic shared history"), {
    timeout: 15000,
  });
  await app.waitUntil(() => guest().state === "connected");
  await app.type("id:message:editor", "@synthetic");
  await app.waitFor("role:option[synthetic.txt]");
  await app.press("role:option[synthetic.txt]");
  if (capture) await app.screenshot(".nsh/guest-file-mention.png");
  await app.press("id:message:submit");
  await app.waitUntil(() => JSON.parse(app.storage()["owner-sharing"]).reviews?.length === 1);
  await app.keyboard.press("mod+shift+o");
  await app.press("role:button[Sharing]");
  await app.press("role:button[Reviews]");
  await app.press("role:button[Allow]");
  await app.waitUntil(() => JSON.parse(app.storage()["owner-sharing"]).reviews.length === 0);
  await app.keyboard.press("mod+shift+o");
  await app.press("role:button[Sharing]");
  await app.press("role:button[Shared with me]");
  await app.press("Synthetic shared conversation");
  await app.waitUntil(() =>
    guest().items?.some((text: string) => text.trim() === "@synthetic.txt"),
  );
  expect(guest().items.some((text: string) => text.trim() === "@synthetic.txt")).toBe(true);
}, 30000);
