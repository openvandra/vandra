import { expect, open, test } from "nsh/test";
import { COMMAND_TIMEOUT_MS } from "./src/client/timeout.ts";

for (const scene of ["pair", "add", "rename"]) {
  test(`${scene} has a manual way forward after a lost request`, async () => {
    const app = await open("./RecoveryProbe.tsx", {
      platform: "macos",
      width: 960,
      height: 960,
      clock: {},
      storage: { scene },
    });
    if (scene === "rename") {
      await app.waitFor("Sample Net");
      await app.press("Sample Net");
      await app.type("id:rename-network", " Next");
      await app.press("role:button[Save]");
    }
    await app.waitUntil(() => app.storage().writes === "1");
    // The code request can start while the page is mounting. Assert both
    // transitions independently of the time already spent rendering it.
    await app.clock!.runFor(COMMAND_TIMEOUT_MS + 700);
    expect(app.storage().disconnected).toBe("yes");
    expect(app.storage().connected).toBe("true");
    expect(app.storage().writes).toBe("1");
    if (!app.count("id:write-abandon")) await app.press("id:write-check");
    await app.waitFor("id:write-abandon");
    if (scene === "rename") {
      await app.press("id:write-retry");
    } else {
      await app.press("id:write-abandon");
      expect(app.storage().writes).toBe("1");
      await app.press(scene === "add" ? "role:button[New invite]" : "role:button[New code]");
    }
    await app.waitUntil(() => app.storage().writes === "2");
    expect(app.storage().sameAction).toBe("true");
  });
}
