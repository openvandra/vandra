import { expect, open, test } from "nsh/test";

type SwitchStats = {
  phase: string;
  connected: boolean;
  nodeId: string;
  selected: string;
  catchingUp: boolean;
  itemCount: number;
  firstId: string;
  base: string;
  moreHistory: boolean;
  loadingHistory: boolean;
  sessions: number;
  error: string;
};

async function openProbe() {
  const app = await open("./SessionSwitchProbe.tsx", {
    platform: "macos",
    width: 1100,
    height: 760,
  });
  await app.waitUntil(() => app.storage().ready === "yes", { timeout: 15000 });
  return app;
}

function stats(app: Awaited<ReturnType<typeof openProbe>>): SwitchStats {
  return JSON.parse(app.storage()["switch-stats"] ?? "{}") as SwitchStats;
}

test("Node never replies: A -> B -> A shows A content and scroll position immediately, can scroll and type", async () => {
  const app = await openProbe();

  // Open Alpha conversation and wait for its tail messages to render.
  await app.press("id:sidebar-row:sess-a >> role:button >> nth=0");
  await app.waitFor(
    "text:Alpha answer 70: verified workspace details and rendered output cleanly across all panes.",
  );
  await app.wait(200);
  const unmountsBefore = Number(app.storage()["conversation-unmounts"] ?? "0");

  // Scroll up in Alpha so we are away from the bottom (Scroll to end button appears).
  await app.scroll("id:transcript", -900);
  await app.waitFor("role:button[Scroll to end]");
  await app.wait(200);

  // Make Node completely silent from now on.
  await app.press("id:probe-silent");
  await app.waitUntil(() => app.storage()["node-mode"] === "silent");

  // Switch to uncached Beta: frame and composer appear immediately and accept typing.
  await app.press("id:sidebar-row:sess-b >> role:button >> nth=0");
  await app.waitUntil(() => stats(app).selected === "sess-b", { timeout: 5000 });
  await app.waitFor("id:message:editor");
  await app.type("id:message:editor", "Draft in Beta while silent");
  expect(app.value("id:message:editor")).toContain("Draft in Beta while silent");

  // Switch back to Alpha while Node still never replies:
  // Alpha's cached messages AND scrolled-up position must be immediately present!
  await app.press("id:sidebar-row:sess-a >> role:button >> nth=0");
  await app.waitUntil(() => stats(app).selected === "sess-a", { timeout: 5000 });
  expect(stats(app).itemCount).toBe(100);
  // Restored scrolled-up position keeps "Scroll to end" visible (did not jump back to end).
  await app.waitFor("role:button[Scroll to end]");

  // Can still scroll and type in Alpha while Node never replies.
  await app.scroll("id:transcript", -400);
  await app.type("id:message:editor", "Typed in Alpha while silent");
  expect(app.value("id:message:editor")).toContain("Typed in Alpha while silent");

  // Switching A -> B -> A must not unmount/rebuild the Conversation page.
  const unmountsAfter = Number(app.storage()["conversation-unmounts"] ?? "0");
  expect(unmountsAfter - unmountsBefore).toBe(0);
}, 60000);

test("disconnect keeps shown conversation and sidebar lists visible without blanking and marks offline", async () => {
  const app = await openProbe();

  await app.press("id:sidebar-row:sess-a >> role:button >> nth=0");
  await app.waitFor(
    "text:Alpha answer 70: verified workspace details and rendered output cleanly across all panes.",
  );

  await app.press("id:probe-disconnect");
  await app.waitUntil(() => !stats(app).connected, { timeout: 5000 });
  await app.wait(200);

  // Shown conversation and sidebar rows stay intact; offline indicator appears; catchingUp is false.
  expect(stats(app).itemCount).toBe(100);
  expect(stats(app).catchingUp).toBe(false);
  expect(app.shows("id:sidebar-row:sess-a")).toBe(true);
  expect(app.shows("id:sidebar-row:sess-b")).toBe(true);
  await app.waitFor("text:Offline");
  await app.waitFor(
    "text:Alpha answer 70: verified workspace details and rendered output cleanly across all panes.",
  );
}, 60000);

test("load earlier messages unlocks after timeout when Node never replies and succeeds on retry", async () => {
  const app = await openProbe();

  await app.press("id:sidebar-row:sess-a >> role:button >> nth=0");
  await app.waitFor(
    "text:Alpha answer 70: verified workspace details and rendered output cleanly across all panes.",
  );
  expect(stats(app).moreHistory).toBe(true);

  // Make readLog hang forever, then scroll up and trigger Load earlier messages.
  await app.press("id:probe-hang-earlier");
  await app.waitUntil(() => app.storage()["earlier-mode"] === "hang");
  await app.scroll("id:transcript", -900);
  await app.waitFor("role:button[Scroll to end]");
  await app.scroll("id:transcript", -6000);
  await app.wait(100);
  if (app.count("id:older-messages") > 0 && app.enabled("id:older-messages")) {
    await app.press("id:older-messages");
  }

  // Must unlock after timeout (loadingHistory returns to false) and allow retry.
  await app.waitUntil(() => !stats(app).loadingHistory && stats(app).error.length > 0, {
    timeout: 5000,
  });
  await app.waitUntil(
    () => app.count("id:older-messages") > 0 && app.enabled("id:older-messages"),
    { timeout: 5000 },
  );

  // Allow earlier reads again and click Load earlier messages to retry -> succeeds!
  await app.press("id:probe-allow-earlier");
  await app.waitUntil(() => app.storage()["earlier-mode"] === "allow");
  await app.press("id:older-messages");
  await app.waitUntil(() => stats(app).base === "0" && !stats(app).loadingHistory, {
    timeout: 8000,
  });
  expect(stats(app).firstId).toBe("Alpha-u-0");
}, 60000);

test("pending fork on A neither disables B nor leaks errors or unlocks B on late rejection", async () => {
  const app = await openProbe();

  // Open Alpha and start a hanging fork operation.
  await app.press("id:sidebar-row:sess-a >> role:button >> nth=0");
  await app.waitFor(
    "text:Alpha answer 70: verified workspace details and rendered output cleanly across all panes.",
  );
  const unmountsBefore = Number(app.storage()["conversation-unmounts"] ?? "0");

  await app.waitUntil(() => app.count("label:More reply actions") > 0, { timeout: 5000 });
  const alphaActions = app.count("label:More reply actions");
  await app.press(`label:More reply actions >> nth=${alphaActions - 1}`);
  await app.press("Fork from here");
  await app.waitUntil(() => app.storage()["fork-started:sess-a"] === "yes", { timeout: 5000 });
  await app.waitFor("label:Creating fork…");
  expect(app.enabled("label:Creating fork…")).toBe(false);
  expect(app.enabled("id:message:editor")).toBe(true);

  // Switch to Beta while Alpha's fork is still pending: Beta's composer must stay enabled.
  await app.press("id:sidebar-row:sess-b >> role:button >> nth=0");
  await app.waitUntil(() => stats(app).selected === "sess-b", { timeout: 5000 });
  await app.waitFor(
    "text:Beta answer 10: verified workspace details and rendered output cleanly across all panes.",
  );
  await app.waitUntil(() => app.enabled("id:message:editor"), { timeout: 5000 });
  await app.type("id:message:editor", "Draft in B while A forks");
  expect(await app.value("id:message:editor")).toContain("Draft in B while A forks");

  // Only the selected reply action should lock while its fork is in flight.
  expect(app.count("label:Creating fork…")).toBe(0);
  await app.waitUntil(() => app.count("label:More reply actions") > 0, { timeout: 5000 });
  const betaActions = app.count("label:More reply actions");
  await app.press(`label:More reply actions >> nth=${betaActions - 1}`);
  await app.press("Fork from here");
  await app.waitUntil(() => app.storage()["fork-started:sess-b"] === "yes", { timeout: 5000 });
  await app.waitFor("label:Creating fork…");
  expect(app.enabled("label:Creating fork…")).toBe(false);
  expect(app.enabled("id:message:editor")).toBe(true);

  // Reject Alpha's pending fork while viewing Beta:
  // Beta must NOT show Alpha's error AND must NOT be prematurely unlocked.
  await app.press("id:probe-reject-fork-a");
  await app.waitUntil(() => app.storage()["fork-rejected:sess-a"] === "yes", { timeout: 5000 });
  await app.wait(200);
  expect(app.count("Synthetic fork failure on A")).toBe(0);
  expect(app.enabled("label:Creating fork…")).toBe(false);
  expect(app.enabled("id:message:editor")).toBe(true);

  // Resolving Beta's own fork unlocks Beta cleanly, still with zero Conversation unmounts.
  await app.press("id:probe-resolve-fork-b");
  await app.waitUntil(() => app.storage()["fork-resolved:sess-b"] === "yes", { timeout: 5000 });
  await app.waitUntil(() => app.enabled("id:message:editor"), { timeout: 5000 });
  await app.waitUntil(() => app.count("label:Creating fork…") === 0);
  const unmountsAfter = Number(app.storage()["conversation-unmounts"] ?? "0");
  expect(unmountsAfter - unmountsBefore).toBe(0);
}, 60000);

test("Back and Forward revisit the owning Node before opening a conversation", async () => {
  const app = await openProbe();
  await app.press("id:sidebar-row:sess-a >> role:button >> nth=0");
  await app.waitUntil(() => stats(app).selected === "sess-a");
  const first = stats(app).nodeId;
  const second = app.storage()["remote-key"];
  await app.press(`id:sidebar-row:${second}:sess-m2 >> role:button >> nth=0`);
  await app.waitUntil(() => stats(app).selected === "sess-m2");
  expect(stats(app).nodeId).toBe(second);
  await app.press("role:button[Back]");
  await app.waitUntil(() => stats(app).selected === "sess-a");
  expect(stats(app).nodeId).toBe(first);
  await app.press("role:button[Forward]");
  await app.waitUntil(() => stats(app).selected === "sess-m2");
  expect(stats(app).nodeId).toBe(second);
});

test("Fork from latest reply on A cannot block B or report A's error there", async () => {
  const app = await openProbe();
  const fork = "role:menuitem[Fork from latest reply]";
  for (const id of ["sess-a", "sess-b"]) {
    await app.press(`id:sidebar-row:${id} >> role:button >> nth=0`);
    await app.waitUntil(() => stats(app).selected === id && stats(app).itemCount > 0);
    await app.waitFor("id:message:editor");
    await app.press("label:Conversation actions");
    await app.waitFor(fork);
    expect(app.enabled(fork)).toBe(true);
    await app.press(fork);
    await app.waitUntil(() => app.storage()[`fork-started:${id}`] === "yes");
  }
  await app.press("id:probe-reject-fork-a");
  await app.waitUntil(() => app.storage()["fork-rejected:sess-a"] === "yes");
  await app.press("label:Conversation actions");
  await app.waitFor(fork);
  expect(app.enabled(fork)).toBe(false);
  expect(app.texts().join(" ").includes("Synthetic fork failure on A")).toBe(false);
});

async function reconnectPastTail(delay: number) {
  const app = await openProbe();
  await app.press("id:sidebar-row:sess-a >> role:button >> nth=0");
  await app.waitUntil(() => stats(app).itemCount === 100);
  await app.wait(200);
  await app.scroll("id:transcript", -2100);
  await app.waitFor("role:button[Scroll to end]");
  await app.press("id:probe-disconnect");
  await app.waitUntil(() => !stats(app).connected);
  if (delay) await app.wait(delay);
  await app.press("id:probe-reconnect");
  await app.waitUntil(() => stats(app).connected && stats(app).firstId === "Later-u-30");
  await app.waitUntil(() => app.count("role:button[Scroll to end]") === 0);
  await app.waitFor(
    "text:Later answer 80: verified workspace details and rendered output cleanly across all panes.",
  );
}

test("reconnecting past the visible history window follows the replacement tail", () =>
  reconnectPastTail(0));

for (const delay of [150, 500]) {
  test(`the replacement tail stays pinned after a ${delay}ms interruption`, () =>
    reconnectPastTail(delay));
}

test("Home at the start preserves the first sentence across a session round trip", async () => {
  const app = await openProbe();
  const openSession = async (id: string) => {
    await app.press(`id:sidebar-row:${id} >> role:button >> nth=0`);
    await app.waitUntil(
      () => stats(app).selected === id && !stats(app).catchingUp && stats(app).itemCount > 0,
    );
  };
  const first = "text:Beta question 1";
  const lastBeta =
    "text:Beta answer 10: verified workspace details and rendered output cleanly across all panes.";
  const lastAlpha =
    "text:Alpha answer 70: verified workspace details and rendered output cleanly across all panes.";
  const y = () => app.layout(first)?.y ?? Number.NaN;
  const button = "role:button[Scroll to end]";
  await openSession("sess-b");
  await app.waitFor(lastBeta);
  await app.scroll("id:transcript", -450);
  await app.waitFor(button);
  await app.press(button);
  await app.waitUntil(() => app.count(button) === 0);
  await app.scroll("id:transcript", -2100);
  await app.waitFor(first);
  await app.waitFor(button);
  await app.waitUntil(() => Number.isFinite(y()));
  const before = y();
  await app.keyboard.press("Home");
  await app.waitUntil(() => Math.abs(y() - before) <= 4 && app.count(button) === 1);
  await openSession("sess-a");
  await app.waitFor(lastAlpha);
  await app.waitUntil(() => app.count(button) === 0);
  await openSession("sess-b");
  await app.waitFor(first);
  await app.waitFor(button);
  await app.waitUntil(() => Math.abs(y() - before) <= 4);
  expect(Math.abs(y() - before)).toBeLessThanOrEqual(4);
  expect(app.count(button)).toBe(1);
}, 60000);
