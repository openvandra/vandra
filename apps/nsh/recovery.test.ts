import { expect, open, test } from "nsh/test";
import { COMMAND_TIMEOUT_MS } from "./src/client/timeout.ts";

const capture = false;

for (const [scene, action] of [
  ["revoke", "role:button[Revoke]"],
  ["password", "id:password-turn-off"],
] as const) {
  test(`${scene} retries once when the user confirms a missing write after reconnect`, async () => {
    const app = await open("./RecoveryProbe.tsx", {
      platform: "macos",
      colorScheme: "dark",
      width: scene === "revoke" ? 1360 : 920,
      height: 640,
      clock: {},
      storage: { scene },
    });
    await app.waitFor(action);
    await app.press(action);
    await app.waitUntil(() => app.storage().writes === "1");
    await app.clock!.runFor(COMMAND_TIMEOUT_MS + 100);
    expect(app.storage().connected).toBe("false");
    expect(app.count("id:write-retry")).toBe(0);
    await app.clock!.runFor(600);
    expect(app.storage().connected).toBe("true");
    expect(app.storage().writes).toBe("1");
    expect(app.count("id:write-retry")).toBe(0);
    await app.press("id:write-check");
    await app.waitFor("id:write-retry");
    await app.waitFor("id:write-abandon");
    expect(app.storage().checks).toBe("1");
    expect(app.storage().checkedFirst).toBe("true");
    expect(app.storage().writes).toBe("1");
    if (capture) await app.screenshot(`.nsh/${scene}.png`);
    await app.press("id:write-retry");
    await app.waitUntil(() => app.storage().writes === "2");
    await app.clock!.runFor(COMMAND_TIMEOUT_MS + 100);
    expect(app.storage().sameAction).toBe("true");
    expect(app.storage().writes).toBe("2");
  });
}
