import { expect, open, test } from "nsh/test";

for (const platform of ["macos", "ios"] as const) {
  test(`${platform} can take over a repeatedly failing saved pairing without erasing it`, async () => {
    const app = await open("./RestoreChoicesProbe.tsx", {
      platform,
      width: platform === "macos" ? 1100 : 390,
      height: 840,
      modules: { "vandra-mobile": { "LanDiscovery.scan": () => "[]" } },
    });
    if (platform === "macos") {
      await app.waitFor("id:start-network");
      await app.press("Reconnect saved pairing");
    }
    await app.waitUntil(() => app.storage().reads === "2");
    if (platform === "macos") {
      await app.press("id:start-network");
      await app.waitUntil(() => app.storage().started === "yes", { timeout: 600 });
    } else {
      await app.type("id:pair-link", "vandra:invalid");
      await app.press("id:pair");
    }
    await new Promise((resolve) => setTimeout(resolve, 1200));
    expect(app.storage().reads).toBe("2");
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
