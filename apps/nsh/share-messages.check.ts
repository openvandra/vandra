import { expect, open, test } from "nsh/test";

const capture = false;
const platform = "macos" as "macos" | "ios" | "android";

// The dialog around the messages has to give them a height, which the view
// gallery cannot show: only the real page has that dialog.
test("messages longer than the page can be chosen for a share link", async () => {
  const app = await open("../NodeProbe.tsx", {
    network: "live",
    platform,
    ...(platform === "macos" ? { width: 1100, height: 600 } : {}),
  });
  const state = () => JSON.parse(app.storage().client);
  await app.waitUntil(() => state().phase === "unpaired", { timeout: 20000 });
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 20000 });
  // The probe's shortcut for a new conversation does not arrive on Android.
  // The client is connected a moment before the page for pairing goes.
  await app.waitFor("id:message:editor");
  await app.type("id:message:editor", "say Begin.");
  await app.press("id:message:submit");
  await app.waitUntil(() => !!state().selected && state().sessions[0]?.state === 1, {
    timeout: 15000,
  });
  type Shown = { id: string; kind: string; text: string };
  const messages = (): Shown[] =>
    state().items.filter((item: Shown) => item.kind === "user" || item.kind === "agent");
  const paragraph = "Synthetic words enough to fill more than one line of any window. ".repeat(40);
  // The run without a space is just under the length at which one is folded.
  // The last, short one leaves room to scroll the long ones out at the top.
  for (const reply of [paragraph.trim(), "0123456789abcdef".repeat(62), "Done."]) {
    await app.paste("id:message:editor", { text: `say ${reply}` });
    await app.press("id:message:submit");
    await app.waitUntil(
      () => messages().some((item) => item.text === reply) && state().sessions[0].state === 1,
      { timeout: 30000 },
    );
  }

  await app.press("label:Conversation actions");
  await app.press("Share");
  await app.press("role:button[Whole conversation]");
  await app.waitFor("id:share-mode");
  await app.press("id:share-mode");
  await app.press("Picked");
  await app.wait(1000);

  const list = app.layout("role:dialog >> id:transcript")!;
  const rows = messages().filter((item) => item.text.length > 100);
  expect(rows).toHaveLength(4);
  let chosen = 0;
  // The page opens at the end, so from the last message to the first.
  for (const { id, kind, text } of rows.toReversed()) {
    const words = () => app.layout(`role:dialog >> text:${text}`);
    // Its end about the middle of the page, its start out of sight. A finger
    // moves the page by less than its height; a row far off is not made.
    // A long message of the user's is folded until asked for; until then its
    // words are laid out taller than what shows of them.
    const fold = `role:dialog >> id:transcript:message:${id} >> text:Show all`;
    let folded = kind === "user";
    for (let i = 0; i < 40; i++) {
      if (folded && app.count(fold) === 1) {
        await app.press(fold);
        await app.wait(300);
        folded = false;
      }
      const now = folded ? null : words();
      const far = now
        ? now.y + now.height - list.y - Math.min(list.height / 2 + 60, now.height - 60)
        : -list.height;
      if (Math.abs(far) < 20) break;
      const most = list.height / 2;
      await app.scroll("role:dialog >> id:transcript", Math.max(-most, Math.min(most, far)));
      await app.wait(300);
    }
    const at = words()!;
    const choice = app.layout(`id:share-select:${id}`)!;
    console.log(`SHARE ${kind} ${JSON.stringify({ list, choice, words: at })}`);
    expect(at.y < list.y - 30 && at.y + at.height > list.y + 40).toBe(true);
    // The platform holds the checkbox on the page as it scrolls; a headless
    // run has no platform and knows only where layout first put it.
    if (platform !== "macos") {
      expect(choice.y >= list.y && choice.y + choice.height <= list.y + list.height).toBe(true);
      // Nor is it under the bar an unfolded message has across the top of the
      // page, 40 points high. Its button is there, so the bar is.
      if (kind === "user") {
        expect(app.count("role:dialog >> text:Collapse")).toBe(1);
        expect(choice.y >= list.y + 40).toBe(true);
      }
    }
    // Between its checkbox and the row's own padding.
    expect(at.x >= choice.x + choice.width).toBe(true);
    // Android's points are fractions of its pixels, whose sums differ in the fifth
    // decimal: a hundredth of a point is no overlap.
    expect(at.x + at.width <= list.x + list.width - 16 + 0.01).toBe(true);
    if (capture) await app.screenshot(`.nsh/share-messages-${platform}-${chosen}.png`);
    await app.press(`id:share-select:${id}`);
    chosen += 1;
    await app.waitFor(`text:${chosen} selected`);
    // This message's own checkbox, not one more of them.
    expect(app.accessibility(`id:share-select:${id}`)?.checked).toBe("true");
    // A test's press first drags what is near an edge towards the middle, on
    // Android far enough to bring the message's start back. The checkbox is
    // beside that start when it shows, and held on the page while it does not.
    const after = words()!;
    const held = app.layout(`id:share-select:${id}`)!;
    console.log(`SHARE pressed ${JSON.stringify({ words: after.y, choice: held.y })}`);
    if (platform !== "macos") {
      const top = list.y + (kind === "user" ? 48 : 8);
      expect(Math.abs(held.y - Math.max(top, after.y)) <= 12).toBe(true);
    }
  }

  await app.press("role:dialog >> role:button[Share]");
  await app.waitFor("role:button[Create link]");
}, 240000);
