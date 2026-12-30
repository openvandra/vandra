import { expect, open, test } from "nsh/test";

for (const platform of ["macos", "ios"] as const) {
  test(`${platform} can take over a repeatedly failing saved pairing without erasing it`, async () => {
    const app = await open("./RestoreChoicesProbe.tsx", {
      platform,
      width: platform === "macos" ? 1100 : 390,
      height: 840,
      modules: { "vandra-mobile": { "LanDiscovery.scan": () => "[]" } },
    });
    let expectedReads: number;
    if (platform === "macos") {
      await app.waitFor("id:start-network");
      await app.waitUntil(() => app.enabled("id:start-network"));
      await app.press("Reconnect saved pairing");
      // Count from the manual restore, excluding startup's pending-pairing checks.
      await app.waitUntil(() => app.storage()["restore-base"] !== undefined);
      const base = Number(app.storage()["restore-base"]);
      await app.waitUntil(() => Number(app.storage().reads) === base + 2);
      await app.waitUntil(() => app.enabled("id:start-network"));
      // Starting checks the saved identity once and must not overwrite it.
      expectedReads = base + 3;
      await app.press("id:start-network");
      await app.waitFor("Could not start");
    } else {
      expectedReads = 2;
      await app.waitUntil(() => Number(app.storage().reads) === expectedReads);
      await app.type("id:pair-link", "vandra:invalid");
      await app.press("id:pair");
    }
    await new Promise((resolve) => setTimeout(resolve, 1200));
    expect(Number(app.storage().reads)).toBe(expectedReads);
    expect(app.storage().started).toBeUndefined();
    expect(app.storage().cleared).toBeUndefined();
  });
}

for (const result of ["cancel", "invalid code"]) {
  test(`iOS resumes the saved pairing after a scan ends with ${result}`, async () => {
    let scans = 0;
    const app = await open("./RestoreChoicesProbe.tsx", {
      platform: "ios",
      width: 390,
      height: 840,
      modules: {
        "vandra-mobile": {
          "LanDiscovery.scan": () => "[]",
          "QrScanner.scan": () => {
            scans++;
            return result === "cancel" ? null : "not a pairing link";
          },
        },
      },
    });
    await app.waitUntil(() => app.storage().reads === "2");
    await app.press("id:scan-pairing");
    await app.waitUntil(() => scans === 1);
    await app.waitUntil(() => Number(app.storage().reads) >= 3, { timeout: 2400 });
    expect(app.storage().cleared).toBeUndefined();
  });
}
