import { expect, open, test } from "nsh/test";

const capture = false;

type Stats = {
  reads: number;
  maxConcurrent: number;
  readsByLog: Record<string, number>;
  base: string;
  itemCount: number;
  firstId: string;
  selected?: string;
  error: string;
  moreHistory: boolean;
  loadingHistory: boolean;
  historyLimited: boolean;
};

async function openScenario(scenario: string) {
  const app = await open("./HistoryFillProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 760,
    storage: { scenario },
  });
  await app.waitUntil(
    () => app.storage().ready === "yes" || Boolean(app.storage()["probe-error"]),
    { timeout: 10000 },
  );
  expect(app.storage()["probe-error"]).toBeUndefined();
  return app;
}

function stats(app: Awaited<ReturnType<typeof openScenario>>): Stats | undefined {
  const raw = app.storage()["history-fill-stats"];
  return raw ? (JSON.parse(raw) as Stats) : undefined;
}

test("auto-loads earlier history when tail 100 entries are all tool calls of the last turn", async () => {
  const app = await openScenario("tool-tail");
  await app.waitUntil(
    () => {
      const s = stats(app);
      return Boolean(s && s.reads > 0 && !s.loadingHistory && s.base === "0");
    },
    { timeout: 8000 },
  );
  await app.waitFor("text:All checks completed cleanly.");
  // Latest reply stays anchored at the bottom (no Scroll-to-end button shown).
  await app.waitUntil(() => app.count("role:button[Scroll to end]") === 0, { timeout: 5000 });
  // The last turn's user prompt and earlier turns are loaded into the transcript.
  const s = stats(app)!;
  expect(s.maxConcurrent).toBe(1);
  expect(s.firstId).toBe("s1-prev-u-0");
  expect(s.moreHistory).toBe(false);
  await app.wait(250);
  if (capture) await app.screenshot(".nsh/history-fill-mac.png");
});

test("auto-loads earlier history when content starts at a turn boundary but is shorter than one viewport", async () => {
  const app = await openScenario("short-viewport");
  await app.waitUntil(
    () => {
      const s = stats(app);
      return Boolean(s && s.reads > 0 && !s.loadingHistory && s.base === "0");
    },
    { timeout: 8000 },
  );
  await app.waitFor("text:Looks good.");
  const s = stats(app)!;
  expect(s.maxConcurrent).toBe(1);
  expect(s.firstId).toBe("short-prev-u-0");
  await app.waitUntil(() => app.count("role:button[Scroll to end]") === 0, { timeout: 5000 });
});

test("does not over-fetch past an agent-initiated woken turn that already fills the viewport", async () => {
  const app = await openScenario("woken-turn");
  await app.waitUntil(
    () => app.texts().some((text) => text.startsWith("Autonomous wake-up report #")),
    { timeout: 8000 },
  );
  await app.wait(400);
  const s = stats(app)!;
  expect(s.reads).toBe(0);
  expect(s.moreHistory).toBe(true);
});

test("stops auto-loading on read failure without retrying infinitely and keeps manual retry button", async () => {
  const app = await openScenario("read-failure");
  await app.waitUntil(
    () => {
      const s = stats(app);
      return Boolean(
        s &&
          s.reads === 1 &&
          !s.loadingHistory &&
          s.error.includes("Synthetic history read failure"),
      );
    },
    { timeout: 8000 },
  );
  await app.wait(500);
  expect(stats(app)!.reads).toBe(1);
  expect(app.count("id:older-messages")).toBe(1);
  expect(app.enabled("id:older-messages")).toBe(true);

  await app.press("id:allow-retry");
  await app.waitFor("text:retry-allowed");
  await app.press("id:older-messages");
  await app.waitUntil(
    () => {
      const s = stats(app);
      return Boolean(s && s.base === "0" && !s.loadingHistory);
    },
    { timeout: 8000 },
  );
  expect(stats(app)!.firstId).toBe("s1-prev-u-0");
});

test("shows loading indicator during auto-load and isolates stale reads across session switch", async () => {
  const app = await openScenario("switch-mid-load");
  await app.waitUntil(() => stats(app)?.loadingHistory === true, { timeout: 8000 });
  await app.waitFor("text:Loading earlier messages…");
  expect(stats(app)!.maxConcurrent).toBe(1);

  await app.press("id:switch-s2");
  await app.waitUntil(
    () => {
      const s = stats(app);
      return Boolean(
        s &&
          s.selected === "s2" &&
          !s.loadingHistory &&
          s.base === "0" &&
          s.firstId === "s2-prev-u-0",
      );
    },
    { timeout: 8000 },
  );

  // Release stale s1 failure after s2 has already loaded: s2 stays clean.
  await app.press("id:release-hold");
  await app.waitFor("text:released");
  await app.wait(250);
  const s = stats(app)!;
  expect(s.selected).toBe("s2");
  expect(s.error).toBe("");
  expect(s.firstId).toBe("s2-prev-u-0");
});

test("stops cleanly when reaching the 1000-item Transcript limit and shows limit notice", async () => {
  const app = await openScenario("hit-limit");
  await app.waitUntil(
    () => {
      const s = stats(app);
      return Boolean(s?.historyLimited && !s.moreHistory && !s.loadingHistory);
    },
    { timeout: 10000 },
  );
  const s = stats(app)!;
  expect(s.itemCount).toBe(1000);
  expect(s.maxConcurrent).toBe(1);
  expect(app.count("id:older-messages")).toBe(0);
  await app.waitFor(
    "text:History limit reached · reopen the conversation to return to recent messages.",
  );
});

test("keeps reading position anchored when scrolled up and loading earlier history", async () => {
  const app = await openScenario("scroll-anchor");
  await app.waitFor(
    "text:Earlier answer 70: verified configuration, lint rules, and build artifacts across the workspace cleanly.",
  );
  await app.wait(300);
  // Already starts at turn boundary and fills > 1 viewport: 0 auto reads.
  expect(stats(app)!.reads).toBe(0);

  await app.scroll("id:transcript", -800);
  await app.waitFor("role:button[Scroll to end]");
  await app.wait(200);
  await app.scroll("id:transcript", -6000);
  await app.wait(200);
  await app.scroll("id:transcript", -6000);
  await app.waitUntil(
    () => {
      const s = stats(app);
      return Boolean(s && s.reads > 0 && !s.loadingHistory && s.base === "0");
    },
    { timeout: 8000 },
  );
  // Remains scrolled up (did not jump back to end).
  expect(app.count("role:button[Scroll to end]")).toBe(1);
});

test("auto-loads earlier history on the guest share page too", async () => {
  const app = await openScenario("guest-tool-tail");
  await app.waitUntil(
    () => {
      const s = stats(app);
      return Boolean(s && s.reads > 0 && !s.loadingHistory && s.base === "0");
    },
    { timeout: 8000 },
  );
  await app.waitFor("text:Guest build reply: every check succeeded.");
  const s = stats(app)!;
  expect(s.maxConcurrent).toBe(1);
  expect(s.firstId).toBe("guest-prev-u-0");
});
