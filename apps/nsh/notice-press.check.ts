import { expect, open, test } from "nsh/test";

test("a pressed notification opens its conversation, whatever the client is in the middle of", async () => {
  const app = await open("../NoticePressProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1100,
    height: 760,
  });
  const state = () => JSON.parse(app.storage().client ?? "{}");
  const until = (what: () => boolean) =>
    app.waitUntil(what, { timeout: 15000 }).catch((cause) => {
      const { client, conversations, failed } = app.storage();
      throw new Error(
        `${cause}: conversations ${conversations ?? "none"}, ${client} ${failed ?? ""}`,
      );
    });
  const ready = () => state().connected && state().settled;
  await until(() => state().phase === "unpaired");
  await app.press("id:pair");
  await until(() => ready() && state().nodes.length === 1);
  const here = state().node;
  const second = state().nodes[0];
  await app.keyboard.press("mod+shift+1");
  await until(() => !!app.storage().conversations);
  const [first, last] = JSON.parse(app.storage().conversations);
  expect(state().selected).toBe(last);

  // Coming back to the app, whose own way back is to the conversation it had.
  await app.keyboard.press("mod+shift+2");
  await until(() => ready() && state().selected === first);
  await new Promise((resolve) => setTimeout(resolve, 500));
  expect(state().selected).toBe(first);
  expect(state().node).toBe(here);
  await app.keyboard.press("mod+shift+3");
  await until(() => state().settled && state().node === second);
  await until(() => state().selected === "on-the-second-node");

  // Pressed where a saved Network of this machine is still to be started.
  await app.keyboard.press("mod+shift+4");
  await until(() => state().run === 1);
  await app.keyboard.press("mod+shift+5");
  await new Promise((resolve) => setTimeout(resolve, 500));
  expect(state().phase).toBe("unpaired");
  await app.keyboard.press("mod+shift+6");
  await until(() => ready() && state().selected === first);
  expect(state().node).toBe(here);

  // Pressed while the saved pairing is being restored.
  await app.keyboard.press("mod+shift+4");
  await until(() => state().run === 2);
  await app.keyboard.press("mod+shift+7");
  await until(() => state().settled && state().node === second);
  await until(() => state().selected === "on-the-second-node");

  // Pressed, and then the reader starts something else before it could open.
  await app.keyboard.press("mod+shift+5");
  await until(() => ready() && state().selected === first);
  await app.keyboard.press("mod+shift+0");
  await app.keyboard.press("mod+n");
  await until(() => ready());
  await new Promise((resolve) => setTimeout(resolve, 1000));
  expect(state().node).toBe(here);
  expect(state().selected).toBe("");
  await app.keyboard.press("mod+shift+3");
  await until(() => state().settled && state().node === second);
  await until(() => state().selected === "on-the-second-node");

  // One of another Network is only spoken of.
  await app.keyboard.press("mod+shift+8");
  await app.waitFor("text:This notification belongs to another Network.", { timeout: 15000 });
  await until(() => state().settled);
  expect(state().node).toBe(second);
  expect(state().selected).toBe("on-the-second-node");

  // A conversation on the other machine, and the settings while it is on the way.
  // Locate by title rather than static sidebar-row testID, which agentui-nsh 0.1.41
  // retains across recycled VirtualList cells while updating the label and press target.
  const row = "role:button[Synthetic first conversation] >> nth=0";
  const listed = async (when: string) => {
    await until(
      () =>
        state().node === second && state().elsewhere.some((ids: string[]) => ids.includes(first)),
    );
    await app.waitFor(row, { timeout: 15000 }).catch(() => {
      const [there, own] = [`${here}:${first}`, first].map((id) =>
        app.count(`id:sidebar-row:${id}`),
      );
      throw new Error(
        `${when}, its row never came: ${there} of it there, ${own} here, ${app.storage().client}`,
      );
    });
  };
  await listed("another Network's");
  await app.keyboard.press("mod+shift+h");
  await app.press(row);
  await app.press("role:button[Settings]");
  await until(() => ready() && state().node === here);
  await new Promise((resolve) => setTimeout(resolve, 1000));
  expect(state().selected).toBe("");
  // Asked for twice, it opens.
  await app.keyboard.press("mod+shift+3");
  await until(() => state().settled && state().selected === "on-the-second-node");
  await listed("asked for twice");
  await app.keyboard.press("mod+shift+h");
  await app.press(row);
  await app.press(row);
  await until(() => ready() && state().selected === first);
  expect(state().node).toBe(here);

  // The window is shown again and the other machine asked for in the same breath.
  await app.keyboard.press("mod+shift+3");
  await until(() => state().settled && state().selected === "on-the-second-node");
  await listed("shown again");
  await app.keyboard.press("mod+shift+i");
  await app.press(row);
  await until(() => ready() && state().selected === first);
  expect(state().node).toBe(here);
  expect(app.texts().some((text) => text.includes("is changing"))).toBe(false);

  // A way that failed is told of, but not to a page gone to since.
  await app.keyboard.press("mod+shift+3");
  await until(() => state().settled && state().selected === "on-the-second-node");
  await listed("a way that failed");
  const lost = () => app.texts().some((text) => text.includes("Synthetic lost pairing"));
  await app.keyboard.press("mod+shift+j");
  await app.press(row);
  await app.press("role:button[Settings]");
  await until(() => !!app.storage().refused && state().settled);
  await new Promise((resolve) => setTimeout(resolve, 500));
  expect(lost()).toBe(false);
  await app.press("label:Projects");
  await listed("after settings");
  await app.keyboard.press("mod+shift+j");
  await until(() => !app.storage().refused);
  await app.press(row);
  await until(lost);
  await app.press(row);
  await until(() => ready() && state().selected === first);

  // Pressed while the client closes: it says no more, and the next one opens it.
  await app.keyboard.press("mod+shift+9");
  await until(() => state().run === 3);
  expect(app.storage().late).toBe("0");
  await app.keyboard.press("mod+shift+6");
  await until(() => ready() && state().selected === first);
  expect(state().node).toBe(here);
  expect(app.storage().failed).toBeUndefined();
}, 120000);
