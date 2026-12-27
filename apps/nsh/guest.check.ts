import { expect, open, test } from "nsh/test";

const capture = false;
test("a second synthetic Network opens a share, sends, and observes revocation", async () => {
  const app = await open("../GuestProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1100,
    height: 760,
  });
  const state = () => JSON.parse(app.storage().client);
  const guest = () => JSON.parse(app.storage().guest || "{}");
  const owner = () => JSON.parse(app.storage()["owner-sharing"] || "{}");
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
  await app.type("id:message:editor", "say Guest reply");
  if (capture) await app.screenshot(".nsh/guest-draft.png");
  await app.press("label:Attach files");
  await app.waitUntil(() => app.enabled("id:message:submit"));
  if (capture) await app.screenshot(".nsh/guest-attachments.png");
  await app.keyboard.press("mod+shift+u");
  await app.press("id:message:submit");
  await app.waitUntil(() => guest().commands.send?.phase === "uncertain");
  await app.press("role:button[Check again]");
  await app.waitUntil(() => guest().commands.send?.phase === "accepted");
  await app.waitUntil(() => owner().reviews?.length === 1);
  expect(owner().attachments).toEqual(["synthetic-guest.txt", "synthetic-guest.png"]);
  await app.keyboard.press("mod+shift+o");
  await app.press("role:button[Sharing]");
  await app.press("role:button[Reviews]");
  if (capture) await app.screenshot(".nsh/share-owner-review.png");
  await app.keyboard.press("mod+shift+u");
  await app.press("role:button[Allow]");
  await app.waitUntil(() => owner().reviews.length === 0);
  await app.press("role:button[Check review outcome]");
  await app.waitUntil(() =>
    Object.values(owner().commands).every(
      (command) => (command as { phase: string }).phase === "accepted",
    ),
  );
  await app.keyboard.press("mod+shift+o");
  await app.press("role:button[Sharing]");
  await app.press("role:button[Shared with me]");
  await app.press("Synthetic shared conversation");
  await app.waitUntil(() => guest().items?.some((text: string) => text.startsWith("Guest reply")));
  if (capture) await app.screenshot(".nsh/guest-conversation.png");
  await app.type("id:message:editor", "wait");
  await app.press("id:message:submit");
  await app.keyboard.press("mod+shift+o");
  await app.press("role:button[Sharing]");
  await app.press("role:button[Reviews]");
  await app.press("role:button[Allow]");
  await app.keyboard.press("mod+shift+o");
  await app.press("role:button[Sharing]");
  await app.press("role:button[Shared with me]");
  await app.press("Synthetic shared conversation");
  await app.waitUntil(() => guest().running === true);
  await app.waitUntil(() => app.enabled("id:message:editor"));
  await app.type("id:message:editor", "say Queued guest reply");
  await app.waitUntil(() => app.enabled("id:message:submit"));
  if (capture) await app.screenshot(".nsh/guest-queue-draft.png");
  await app.press("id:message:submit");
  await app.keyboard.press("mod+shift+o");
  await app.press("role:button[Sharing]");
  await app.press("role:button[Reviews]");
  await app.press("role:button[Allow]");
  await app.keyboard.press("mod+shift+o");
  await app.press("role:button[Sharing]");
  await app.press("role:button[Shared with me]");
  await app.press("Synthetic shared conversation");
  await app.waitUntil(() => guest().queue?.length === 1);
  await app.press("label:Stop");
  await app.waitUntil(() => guest().running === false, { timeout: 15000 });
  await app.press("role:button[Manage queue]");
  await app.press("label:Edit >> nth=0");
  await app.type("id:queue:edit", " edited");
  await app.keyboard.press("mod+shift+u");
  await app.press("Save");
  await app.waitUntil(() => guest().commands.queue?.phase === "uncertain");
  await app.keyboard.press("escape");
  await app.press("Check unknown outcome");
  await app.waitUntil(() => guest().commands.queue?.phase === "accepted");
  expect(guest().queue[0].text).toBe("say Queued guest reply edited");
  if (capture) await app.screenshot(".nsh/guest-queue.png");
  await app.keyboard.press("mod+shift+u");
  await app.press("label:Edit >> nth=0");
  await app.waitUntil(() => guest().commands.queue?.phase === "uncertain");
  expect(app.enabled("id:message:editor")).toBe(false);
  await app.press("Check unknown outcome");
  await app.waitUntil(
    () => guest().commands.queue?.phase === "accepted" && guest().queue.length === 0,
  );
  await app.type("id:message:editor", " restored");
  if (capture) await app.screenshot(".nsh/guest-edit-back.png");
  await app.press("id:message:submit");
  await app.keyboard.press("mod+shift+o");
  await app.press("role:button[Sharing]");
  await app.press("role:button[Reviews]");
  await app.waitUntil(() => owner().reviews.length === 1);
  await app.press("role:button[Allow]");
  await app.keyboard.press("mod+shift+o");
  await app.press("role:button[Sharing]");
  await app.press("role:button[Shared with me]");
  await app.press("Synthetic shared conversation");
  await app.waitUntil(() => guest().items?.includes("Queued guest reply edited restored"));
  await app.waitUntil(() => guest().queue.length === 0 && !guest().running);
  await app.type("id:message:editor", "say This guest message is refused");
  await app.press("id:message:submit");
  await app.keyboard.press("mod+shift+o");
  await app.press("role:button[Sharing]");
  await app.press("role:button[Reviews]");
  await app.waitUntil(() => owner().reviews.length === 1);
  await app.press("role:button[Refuse]");
  await app.waitUntil(
    () =>
      owner().reviews.length === 0 &&
      Object.values(owner().commands).some(
        (command) =>
          (command as { operation: string; phase: string }).operation === "deny" &&
          (command as { phase: string }).phase === "accepted",
      ),
  );
  await app.keyboard.press("mod+shift+o");
  await app.press("role:button[Sharing]");
  await app.press("role:button[Shared with me]");
  await app.press("Synthetic shared conversation");
  await app.keyboard.press("mod+shift+r");
  await app.waitUntil(() => guest().state === "ended", { timeout: 15000 });
}, 60000);
