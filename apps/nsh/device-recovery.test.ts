import { expect, open, test } from "nsh/test";

const capture = false;
const start = (scene: "devices" | "provider") =>
  open("./DeviceRecoveryProbe.tsx", {
    platform: "macos",
    colorScheme: "dark",
    width: 980,
    height: 820,
    storage: { scene },
  });

type App = Awaited<ReturnType<typeof start>>;

async function checkMissing(app: App) {
  const check = "role:button[Check again]";
  await app.waitFor(check);
  expect(app.count("id:write-retry")).toBe(0);
  // The dialog is last when a row behind it offers the same action.
  await app.press(`${check} >> nth=${app.count(check) - 1}`);
  await app.waitUntil(() => app.storage().checked === "true");
  expect(app.storage().writes).toBe("1");
  await app.waitFor("id:write-retry");
  expect(app.count("id:write-retry")).toBe(1);
  expect(app.count("id:write-abandon")).toBe(1);
}

async function retry(app: App) {
  await app.press("id:write-retry");
  await app.waitUntil(() => app.storage().sameAction === "true");
  await app.waitFor("id:write-retry", { state: "gone" });
  expect(app.storage().writes).toBe("2");
}

test("a lost device revocation can be retried inside its confirmation dialog", async () => {
  const app = await start("devices");
  await app.waitFor("id:device-menu-a");
  await app.press("id:device-menu-a");
  await app.press("id:device-revoke-a");
  await app.press("id:device-confirm-revoke");
  await checkMissing(app);
  expect(app.enabled("id:device-confirm-revoke")).toBe(false);
  if (capture) await app.screenshot(".nsh/revoke.png");
  await retry(app);
  await app.waitFor("id:device-confirm-revoke", { state: "gone" });
});

test("the device list releases the opposite decision only after giving up", async () => {
  const app = await start("devices");
  await app.waitFor("id:device-menu-a");
  await app.press("id:device-menu-a");
  await app.press("id:device-keep-a");
  await app.press("role:button[Dismiss]");
  await checkMissing(app);
  await app.press("id:device-menu-a");
  expect(app.enabled("id:device-revoke-a")).toBe(false);
  expect(app.enabled("id:device-rename-a")).toBe(true);
  await app.keyboard.press("escape");
  await app.press("id:write-abandon");
  await app.press("id:device-menu-a");
  await app.press("id:device-revoke-a");
  await app.press("id:device-confirm-revoke");
  await app.waitUntil(() => app.storage().sameAction === "false");
  expect(app.storage().writes).toBe("2");
});

test("retrying the original provider save preserves the next credential", async () => {
  const app = await start("provider");
  await app.waitFor("id:provider-secret");
  await app.type("id:provider-secret", "first");
  await app.press("id:provider-save");
  await checkMissing(app);
  expect(app.enabled("id:provider-delete")).toBe(false);
  await app.type("id:provider-secret", "second");
  await retry(app);
  await app.press("id:provider-save");
  await app.waitUntil(() => app.storage().fresh === "true");
  expect(app.storage().writes).toBe("3");
});

test("a missing provider deletion can be retried before closing its dialog", async () => {
  const app = await start("provider");
  await app.waitFor("id:provider-delete");
  await app.press("id:provider-delete");
  await app.press("id:provider-confirm-delete");
  await checkMissing(app);
  await retry(app);
  await app.waitFor("id:provider-confirm-delete", { state: "gone" });
});
