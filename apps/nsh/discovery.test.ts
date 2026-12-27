import { expect, open, test } from "nsh/test";

const advert = {
  v: "1",
  net: "ab".repeat(32),
  key: "cd".repeat(32),
  name: "Synthetic Node",
  resolved: "169.254.12.5",
  port: "7979",
};
for (const platform of ["ios", "macos"] as const)
  test(`on ${platform} nearby browsing starts on first launch and selection passes the advertised identity to pairing`, async () => {
    let scans = 0;
    const app = await open("./DiscoveryProbe.tsx", {
      platform,
      modules: {
        "vandra-mobile": {
          "LanDiscovery.scan": () => {
            scans++;
            return JSON.stringify([advert]);
          },
        },
      },
    });
    await app.waitUntil(() => scans === 1);
    expect(app.storage()["nearby-choice"]).toBeUndefined();
    await app.press("role:button[Synthetic Node]");
    expect(JSON.parse(app.storage()["nearby-choice"]).key).toBe(advert.key);
  });

const long = { ...advert, name: "Synthetic Node with a name that takes several lines" };
for (const [what, first, then] of [
  ["comes", [], [advert]],
  ["goes", [advert], []],
  ["grows", [advert], [long]],
] as const)
  test(`a nearby Node that ${what} does not move the field while the keyboard is up`, async () => {
    let scans = 0;
    const app = await open("./DiscoveryProbe.tsx", {
      platform: "ios",
      clock: {},
      modules: {
        "vandra-mobile": { "LanDiscovery.scan": () => JSON.stringify(scans++ ? then : first) },
      },
    });
    const scanned = async (count: number) => {
      await app.waitUntil(() => scans === count);
      await app.clock!.runFor(200);
    };
    await scanned(1);
    const before = app.layout("id:pair-link")!;
    await app.press("Turn keyboard");
    await app.clock!.runFor(5000);
    await scanned(2);
    expect(app.layout("id:pair-link")).toEqual(before);
    // The keyboard takes 250 ms to leave, and 100 ms more are given to the page
    // that scrolls back: until then nothing moves, and right after it does.
    await app.press("Turn keyboard");
    await app.clock!.runFor(300);
    expect(app.layout("id:pair-link")).toEqual(before);
    await app.clock!.runFor(100);
    expect(app.layout("id:pair-link")).not.toEqual(before);
  });
