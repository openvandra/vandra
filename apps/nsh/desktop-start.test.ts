import { expect, open, test } from "nsh/test";

test("a second desktop copy waits for the directory before opening its Network", async () => {
  let locked = true;
  let attempts = 0;
  let identities = 0;
  let managers = 0;
  const app = await open("./App.tsx", {
    platform: "macos",
    width: 1100,
    height: 760,
    modules: {
      "vandra-mobile": { "LanDiscovery.scan": () => "[]" },
      "vandra-keychain": {
        "ManagedNode.claim": () => {
          attempts++;
          return !locked;
        },
        "ManagedNode.resumeLocal": () => true,
        "ManagedNode.upgradeReady": () => false,
        "ManagedNode.exists": () => {
          managers++;
          return false;
        },
        "IdentityFile.backend": () => {
          identities++;
          return "file";
        },
        "IdentityFile.read": () => null,
      },
    },
  });
  await app.waitUntil(() => managers > 0 || app.count("id:retry-open") > 0);
  expect(managers).toBe(0);
  expect(identities).toBe(0);
  expect(app.texts().some((text) => text.includes("already running"))).toBe(true);
  await app.press("id:retry-open");
  await app.waitUntil(() => attempts === 2);
  expect(managers).toBe(0);
  expect(identities).toBe(0);
  locked = false;
  await app.press("id:retry-open");
  await app.waitFor("id:pair-link");
  expect(attempts).toBe(3);
  expect(managers).toBe(1);
  expect(identities).toBe(1);
});

for (const platform of ["ios", "android"] as const) {
  test(`${platform} can pair without the desktop directory lock`, async () => {
    let claims = 0;
    const app = await open("./App.tsx", {
      platform,
      modules: {
        "vandra-mobile": { "LanDiscovery.scan": () => "[]" },
        "vandra-keychain": {
          "ManagedNode.claim": () => {
            claims++;
            return false;
          },
          "IdentityFile.backend": () => "file",
          "IdentityFile.read": () => null,
        },
      },
    });
    await app.waitFor("id:pair-link");
    expect(claims).toBe(0);
  });
}
