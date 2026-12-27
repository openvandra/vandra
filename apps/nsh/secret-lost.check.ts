import { expect, open, test } from "nsh/test";

test("a secret on its way while the app comes back can be given again", async () => {
  const app = await open("../SecretLostProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1000,
    height: 800,
  });
  const state = () => JSON.parse(app.storage().client ?? "{}");
  const until = (what: () => boolean) =>
    app.waitUntil(what, { timeout: 15000 }).catch((cause) => {
      throw new Error(`${cause}: ${JSON.stringify(app.storage())} ${app.texts().join(" | ")}`);
    });
  await app.keyboard.press("mod+shift+1");
  await until(() => state().connected && state().agents > 0);
  for (const [round, key] of ["mod+shift+2", "mod+shift+3"].entries()) {
    await app.keyboard.press(key);
    await until(() => state().waiting === 1);
    await app.type("id:secret-token", "synthetic-value");
    await app.press("id:secret-save");
    await app.waitFor(
      "text:The outcome is not confirmed. Waiting for the Node’s recorded answer.",
      {
        timeout: 5000,
      },
    );
    // Said once the Node was read again.
    await app.waitFor("text:The Node has not received this. Enter it again.", { timeout: 15000 });
    await app.type("id:secret-token", "again");
    await app.press("id:secret-save");
    await until(() => state().waiting === 0);
    expect(app.storage().sent).toBe(String(2 * (round + 1)));
    expect(app.storage().failed).toBeUndefined();
  }
}, 90000);
