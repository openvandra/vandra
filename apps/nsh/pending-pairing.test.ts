import { expect, open, test } from "nsh/test";

async function launch(pending: string) {
  const app = await open("./PendingPairingProbe.tsx", {
    platform: "macos",
    width: 1100,
    height: 850,
    storage: { pending },
  });
  await app.waitUntil(() => app.storage().restored === "yes");
  await app.waitFor("id:pair-link");
  return app;
}

test("cancelling admission leaves a retryable identity without clearing it", async () => {
  const app = await launch("no");
  expect(app.count("id:forget-pending")).toBe(0);
  await app.type("id:pair-link", "first");
  await app.press("id:pair");
  await app.waitUntil(() => !!app.storage().write);
  await app.press("role:button[Cancel pairing]");
  await app.waitFor("id:forget-pending");
  expect(app.storage().pending).toBe("yes");
  expect(app.storage().clears).toBeUndefined();
  await app.press("role:button[Retry pairing]");
  await app.waitUntil(() => JSON.parse(app.storage().write || "{}").writes === 2);
  expect(JSON.parse(app.storage().write).reuse).toBe(true);
});

test("restart shows pending recovery and only confirmed forgetting permits another Node", async () => {
  const app = await launch("yes");
  await app.waitFor("id:forget-pending");
  await app.press("id:forget-pending");
  await app.waitFor("id:forget-pending-confirm");
  expect(app.texts().some((s) => s.includes("revoke"))).toBe(true);
  await app.press("role:button[Cancel]");
  await app.waitFor("id:forget-pending-confirm", { state: "gone" });
  expect(app.storage().pending).toBe("yes");
  expect(app.storage().clears).toBeUndefined();
  await app.type("id:pair-link", "other");
  await app.press("role:button[Retry pairing]");
  await app.waitFor("id:forget-pending");
  await app.waitUntil(() => app.texts().some((s) => s.includes("another Node")));
  expect(app.storage().write).toBeUndefined();
  await app.press("id:forget-pending");
  await app.press("id:forget-pending-confirm");
  await app.waitUntil(() => app.storage().clears === "1");
  await app.waitFor("id:forget-pending", { state: "gone" });
  expect(app.storage().pending).toBe("no");
  await app.type("id:pair-link", "other");
  await app.press("id:pair");
  await app.waitUntil(() => !!app.storage().write);
  expect(JSON.parse(app.storage().write)).toEqual({ writes: 1, reuse: false, node: 3 });
  expect(app.storage().clears).toBe("1");
});

test("a cancelled retry cannot offer Forget while its write settles", async () => {
  const app = await launch("delayed");
  await app.type("id:pair-link", "retry");
  await app.press("role:button[Retry pairing]");
  await app.waitUntil(() => !!app.storage().write);
  await app.press("role:button[Cancel pairing]");
  await app.waitFor("role:button[Cancel pairing]", { state: "gone" });
  expect(app.count("id:forget-pending")).toBe(0);
  await app.press("id:finish-retry");
  await app.waitFor("id:forget-pending");
  expect(app.count("id:forget-pending-confirm")).toBe(0);
  expect(app.storage().clears).toBeUndefined();
});

test("a different empty-roster identity invalidates an open Forget dialog", async () => {
  const app = await launch("yes");
  await app.press("id:schedule-replacement");
  await app.press("id:forget-pending");
  await app.waitFor("id:forget-pending-confirm");
  expect(app.storage().replaced).toBeUndefined();
  await app.waitUntil(() => app.storage().replaced === "yes");
  await app.waitFor("id:forget-pending-confirm", { state: "gone" });
  expect(app.storage().clears).toBeUndefined();
  await app.press("id:forget-pending");
  await app.press("id:forget-pending-confirm");
  await app.waitUntil(() => app.storage().clears === "1");
});
