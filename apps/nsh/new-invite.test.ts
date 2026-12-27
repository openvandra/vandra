import { expect, open, test } from "nsh/test";

for (const scene of ["invite-return", "invite-refused"]) {
  test(`Add machine offers New invite after ${scene === "invite-return" ? "switching Nodes and back" : "a refusal"}`, async () => {
    const app = await open("./RecoveryProbe.tsx", {
      platform: "macos",
      width: 960,
      height: 960,
      storage: { scene },
    });
    if (scene === "invite-return") {
      await app.waitUntil(() => app.storage().initial === "accepted");
      await app.press("id:switch-back");
      await app.waitUntil(() => app.storage().returned === "true");
    }
    await app.waitUntil(() => app.storage().initial === "empty");
    expect(app.storage().writes).toBe("1");
    await app.press("role:button[New invite]");
    await app.waitUntil(() => app.storage().writes === "2");
    expect(app.storage().writes).toBe("2");
  });
}
