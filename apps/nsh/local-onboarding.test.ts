import { expect, open, test } from "nsh/test";

test("first-launch onboarding covers late start, timeout confirmation latch, password removal, and pending identity guard", async () => {
  const app = await open("./LocalOnboardingProbe.tsx", {
    platform: "macos",
    width: 1100,
    height: 760,
    colorScheme: "light",
  });
  const state = () => JSON.parse(app.storage()["onboarding-state"] ?? "{}");
  await app.waitUntil(() => state().busy === false && state().starts === 0);

  // 1. Not found: direct new-network creation column is visible; no local Node card.
  expect(app.count("id:local-node-card")).toBe(0);
  expect(app.count("id:connect-local-node")).toBe(0);
  expect(app.count("id:start-network")).toBe(1);
  expect(app.count("id:refresh-local-node")).toBe(1);

  // 2. Local Node starts later -> Refresh discovers it and promotes local connection.
  await app.press("id:probe-enable-local");
  await app.press("id:refresh-local-node");
  await app.waitUntil(() => state().localNode === "Studio Mac");
  expect(app.count("id:local-node-card")).toBe(1);
  expect(app.count("id:connect-local-node")).toBe(1);
  expect(app.count("id:start-network")).toBe(0);
  expect(app.count("id:new-network")).toBe(1);

  // 3. Same Node toggles password true -> false: clearing password unlocks Connect with no password in target.
  await app.press("id:probe-set-local-password");
  await app.press("id:refresh-local-node");
  await app.waitUntil(() => state().localPassword === true);
  await app.press("id:connect-local-node");
  await app.waitFor("id:local-node-password");
  expect(state().localPairs.length).toBe(0);

  await app.press("id:probe-set-local");
  await app.waitUntil(() => state().localPassword === false);
  await app.waitUntil(() => app.count("id:local-node-password") === 0);
  await app.press("id:connect-local-node");
  await app.waitUntil(() => (state().localPairs?.length ?? 0) === 1);
  expect(state().localPairs[0]).toEqual({
    address: "127.0.0.1:7878",
    name: "Studio Mac",
    data: { os: "macos" },
  });
  expect(state().starts).toBe(0);

  // 4. Discover -> expand New Network -> probe timeout clears localNode -> Start still demands confirmation.
  await app.press("id:new-network");
  await app.waitFor("id:network-name");
  await app.type("id:network-name", "Second Network");
  await app.press("id:probe-clear-local-timeout");
  await app.waitUntil(() => state().localNode === null);
  await app.press("id:start-network");
  await app.waitFor("id:cancel-new-network");
  expect(state().starts).toBe(0);
  await app.press("id:cancel-new-network");
  await app.waitUntil(() => app.count("id:cancel-new-network") === 0);
  expect(state().starts).toBe(0);

  // 5. Pending recovery identity blocks helper start even after confirmation and keeps old identity intact.
  await app.press("id:probe-seed-pending-identity");
  await app.waitUntil(() => state().pendingKeyLen === 32 && state().pendingRecords === 0);
  await app.press("id:start-network");
  await app.waitFor("id:confirm-start-network");
  await app.press("id:confirm-start-network");
  await app.waitUntil(() =>
    String(state().networkError).includes("pairing identity is already saved"),
  );
  expect(state().starts).toBe(0);
  expect(state().pendingKeyLen).toBe(32);
  expect(state().pendingRecords).toBe(0);

  // Store read failure also aborts creation without starting helper.
  await app.press("id:probe-fail-store-read");
  await app.press("id:probe-set-local");
  await app.waitUntil(() => state().localNode === "Studio Mac");
  await app.press("id:start-network");
  await app.waitFor("id:confirm-start-network");
  await app.press("id:confirm-start-network");
  await app.waitUntil(() => String(state().networkError).includes("Identity store unavailable"));
  expect(state().starts).toBe(0);

  // Clearing the store allows confirmed creation to start the helper.
  await app.press("id:probe-clear-store");
  await app.press("id:start-network");
  await app.waitFor("id:confirm-start-network");
  await app.press("id:confirm-start-network");
  await app.waitUntil(() => state().starts === 1 && !state().busy);
  expect(state().lastStartedName).toBe("Second Network");

  // 6. Saved own Network stays unchanged even when a local Node is running on 7878.
  await app.press("id:probe-set-exists");
  await app.waitUntil(() => state().exists === true);
  expect(app.count("id:local-node-card")).toBe(0);
  expect(app.count("role:button[Start saved Network]")).toBe(1);
});

test("submitting Start while the initial local probe is in flight waits and confirms instead of starting directly", async () => {
  const app = await open("./LocalOnboardingDelayedProbe.tsx", {
    platform: "macos",
    width: 1100,
    height: 760,
    colorScheme: "light",
  });
  const state = () => JSON.parse(app.storage()["delayed-state"] ?? "{}");
  await app.waitUntil(() => state().busy === false);
  expect(state().probeFinished).toBe(false);
  expect(app.count("id:network-name")).toBe(1);

  await app.type("id:network-name", "Fast Network");
  await app.press("id:start-network");
  // While the initial probe is still in flight, Start waits rather than launching the helper.
  expect(state().starts).toBe(0);
  await app.press("id:probe-resolve-delayed");
  await app.waitFor("id:cancel-new-network");
  expect(state().probeFinished).toBe(true);
  expect(state().starts).toBe(0);

  await app.press("id:cancel-new-network");
  await app.waitUntil(() => app.count("id:cancel-new-network") === 0);
  expect(state().starts).toBe(0);
});

async function afterEmptyProbe() {
  const app = await open("./LocalOnboardingDelayedProbe.tsx", {
    platform: "macos",
    width: 1100,
    height: 760,
  });
  const state = () => JSON.parse(app.storage()["delayed-state"] ?? "{}");
  await app.waitUntil(() => state().busy === false && state().probes === 1);
  await app.press("id:probe-empty");
  await app.waitUntil(() => state().probeFinished);
  await app.type("id:network-name", "Second Network");
  return { app, state };
}

for (const refresh of [true, false]) {
  test(`Start checks again after an empty first probe with refresh=${refresh}`, async () => {
    const { app, state } = await afterEmptyProbe();
    if (refresh) await app.press("id:refresh-local-node");
    await app.press("id:start-network");
    await app.waitUntil(() => state().starts > 0 || state().probes === 2);
    expect(state().starts).toBe(0);
    await app.waitFor("id:cancel-start-check");
    expect(app.texts().includes("Checking…")).toBe(true);
    await app.press("id:probe-resolve-delayed");
    await app.waitFor("id:confirm-start-network");
    expect(state().probes).toBe(2);
    expect(state().starts).toBe(0);
    await app.press("id:cancel-new-network");
    expect(state().starts).toBe(0);
  });
}

test("cancelling a pending check prevents late creation or confirmation", async () => {
  const { app, state } = await afterEmptyProbe();
  await app.press("id:start-network");
  await app.press("id:cancel-start-check");
  await app.press("id:probe-resolve-delayed");
  await app.waitFor("id:local-node-card");
  expect(app.count("id:confirm-start-network")).toBe(0);
  expect(state().starts).toBe(0);
});

test("a failed helper connection leaves discovery live and no key to reattach", async () => {
  const { app, state } = await afterEmptyProbe();
  await app.press("id:probe-start-helper");
  await app.waitUntil(() => state().stops === 1 && !state().busy);
  expect(state().owned).toBe(false);
  await app.press("id:probe-attach");
  await app.waitUntil(() => state().attached);
  expect(state().attempts).toBe(1);
  await app.press("id:refresh-local-node");
  await app.waitUntil(() => state().probes === 2);
  await app.press("id:probe-resolve-delayed");
  await app.waitFor("id:local-node-card");
  expect(state().starts).toBe(1);
});

test("an initial loopback timeout cannot silently create a second Network", async () => {
  const app = await open("./LocalOnboardingDelayedProbe.tsx", {
    platform: "macos",
    width: 1100,
    height: 760,
  });
  const state = () => JSON.parse(app.storage()["delayed-state"] ?? "{}");
  await app.waitUntil(() => state().busy === false && state().probes === 1);
  await app.type("id:network-name", "Second Network");
  await app.press("id:start-network");
  await app.waitFor("id:cancel-start-check");
  await app.press("id:probe-timeout");
  await app.waitUntil(() => state().starts > 0 || app.count("id:confirm-start-network") > 0);
  expect(state().starts).toBe(0);
  await app.press("id:cancel-new-network");
  expect(state().starts).toBe(0);
});

for (const reply of ["empty", "resolve-delayed"]) {
  test(`nearby results keep Cancel available before a late loopback reply of ${reply}`, async () => {
    const app = await open("./LocalOnboardingDelayedProbe.tsx", {
      platform: "macos",
      width: 1100,
      height: 760,
    });
    const state = () => JSON.parse(app.storage()["delayed-state"] ?? "{}");
    await app.waitUntil(() => state().busy === false && state().probes === 1);
    await app.type("id:network-name", "Second Network");
    await app.press("id:start-network");
    await app.waitFor("id:cancel-start-check");
    await app.press("id:probe-discover");
    await app.waitFor("role:button[Other Node]", { timeout: 9000 });
    expect(app.count("id:cancel-start-check")).toBe(1);
    await app.press("id:cancel-start-check");
    await app.press(`id:probe-${reply}`);
    await app.waitUntil(() => state().probeFinished);
    if (reply === "resolve-delayed") await app.waitFor("id:local-node-card");
    await app.waitUntil(() => app.count("id:cancel-start-check") === 0);
    expect(app.count("id:confirm-start-network")).toBe(0);
    expect(state().starts).toBe(0);
  });
}

test("a saved helper identity survives rollback alongside live discovery", async () => {
  const { app, state } = await afterEmptyProbe();
  await app.press("id:probe-persist");
  await app.waitUntil(() => state().stops === 1 && !state().busy);
  expect(state().owned).toBe(false);
  expect(state().saved).toBe(true);
  await app.press("id:probe-attach");
  await app.waitUntil(() => state().attached);
  expect(state().attempts).toBe(1);
  expect(app.count("id:refresh-local-node")).toBe(1);
  await app.press("id:refresh-local-node");
  await app.waitUntil(() => state().probes === 2);
  await app.press("id:probe-resolve-delayed");
  await app.waitFor("id:local-node-card");
  expect(app.count("role:button[Start saved Network]")).toBe(1);
  expect(state().starts).toBe(1);
  expect(state().saved).toBe(true);
});

for (const probe of ["interrupted", "marker", "truncated"]) {
  test(`Start asks before creating a Network after an inconclusive reply (${probe})`, async () => {
    const app = await open("./LocalOnboardingDelayedProbe.tsx", {
      platform: "macos",
      width: 1100,
      height: 760,
    });
    const state = () => JSON.parse(app.storage()["delayed-state"] ?? "{}");
    await app.waitUntil(() => state().busy === false && state().probes === 1);
    await app.type("id:network-name", "Separate Network");
    await app.press("id:start-network");
    await app.waitFor("id:cancel-start-check");
    await app.press(`id:probe-${probe}`);
    await app.waitUntil(() => state().starts > 0 || app.count("id:confirm-start-network") > 0);
    expect(state().starts).toBe(0);
    await app.press("id:cancel-new-network");
    await app.waitFor("id:confirm-start-network", { state: "gone" });
    expect(state().starts).toBe(0);
  });
}

test("a helper that times out after saving still offers restart and discovery", async () => {
  const { app, state } = await afterEmptyProbe();
  await app.press("id:probe-start-timeout");
  await app.waitUntil(() => state().starts === 1 && !state().busy);
  expect(state().saved).toBe(true);
  expect(state().owned).toBe(false);
  expect(state().attempts).toBe(0);
  await app.waitFor("role:button[Start saved Network]");
  await app.press("id:refresh-local-node");
  await app.waitUntil(() => state().probes === 2);
  await app.press("id:probe-resolve-delayed");
  await app.waitFor("id:local-node-card");
  expect(state().starts).toBe(1);
});
