import { expect, open, test } from "nsh/test";

const removed = "The chosen account was removed. Choose another account.";
const signedOut = "The chosen account is signed out. Sign in or choose another account.";

for (const account of ["missing", "signedOut", "during"]) {
  test(`draft checks a local account before and after preparation (${account})`, async () => {
    const app = await open("./DraftProbe.tsx", {
      platform: "macos",
      width: 1100,
      height: 800,
      storage: { "checkout-mode": "yes", "draft-account": account },
    });
    await app.press("id:checkout-b");
    await app.type("id:message:editor", "Keep this draft");
    await app.keyboard.press("enter");
    const message = account === "signedOut" ? signedOut : removed;
    await app.waitUntil(
      () => !!app.storage().creations || app.texts().some((t) => t.includes(message)),
    );
    if (account === "during") expect(app.storage().prepared).toBe("1");
    else expect(app.storage().prepared).toBeUndefined();
    expect(app.storage().creations).toBeUndefined();
    expect(app.storage()["sent-message"]).toBeUndefined();
    expect(app.texts().some((t) => t.includes(message))).toBe(true);

    await app.press("id:agent-model-picker");
    if (account !== "missing") await app.press("Synthetic provider");
    await app.waitFor("synthetic-model");
    await app.press("synthetic-model");
    await app.press("role:button[Send]");
    await app.waitUntil(() => !!app.storage()["sent-message"]);
    expect(app.storage().prepared).toBe(account === "during" ? "2" : "1");
    expect(app.storage().creations).toBe("1");
    expect(app.storage()["created-provider"]).toBe("synthetic-provider");
    expect(app.storage()["sent-message"]).toBe("Keep this draft");
  });
}
