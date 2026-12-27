import { expect, open, test } from "nsh/test";

type BenchSample = {
  kind: string;
  syncMs: number;
  renderMs: number;
  items: number;
  selected: string;
  nodeId: string;
  at: number;
};

function summarize(values: number[]) {
  const sorted = [...values].sort((a, b) => a - b);
  const mid = Math.floor(sorted.length / 2);
  const median =
    sorted.length % 2 === 1
      ? sorted[mid]!
      : Number(((sorted[mid - 1]! + sorted[mid]!) / 2).toFixed(2));
  const avg = Number((sorted.reduce((s, v) => s + v, 0) / sorted.length).toFixed(2));
  return { runs: values, min: sorted[0]!, median, avg, max: sorted.at(-1)! };
}

test("measures conversation and machine switch latency on 5-machine 7000-session synthetic network", async () => {
  const app = await open("./SessionSwitchBenchProbe.tsx", {
    platform: "macos",
    width: 1100,
    height: 760,
  });
  await app.waitUntil(() => app.storage()["bench-ready"] === "yes", { timeout: 120000 });
  await app.wait(300);

  let lastAt = 0;
  const runStep = async (shortcut: string, expectedKind: string): Promise<BenchSample> => {
    await app.keyboard.press(shortcut);
    await app.waitUntil(
      () => {
        const raw = app.storage()["bench-result"];
        if (!raw) return false;
        const parsed = JSON.parse(raw) as BenchSample;
        return parsed.at > lastAt && parsed.kind === expectedKind;
      },
      { timeout: 30000 },
    );
    const sample = JSON.parse(app.storage()["bench-result"]!) as BenchSample;
    lastAt = sample.at;
    return sample;
  };

  // Warm up A, B, and remote M1 session once (cold opens).
  const coldA = await runStep("mod+shift+1", "same-A");
  const coldB = await runStep("mod+shift+2", "same-B");
  const coldM1 = await runStep("mod+shift+3", "cross-M1");
  await runStep("mod+shift+4", "cross-M0");

  // 5 iterations of same-machine conversation switch (A <-> B).
  const sameSync: number[] = [];
  const sameRender: number[] = [];
  for (let i = 0; i < 5; i++) {
    const toB = await runStep("mod+shift+2", "same-B");
    const toA = await runStep("mod+shift+1", "same-A");
    sameSync.push(toB.syncMs, toA.syncMs);
    sameRender.push(toB.renderMs, toA.renderMs);
  }

  // 5 iterations of cross-machine conversation switch (M0/A <-> M1/A).
  const crossSync: number[] = [];
  const crossRender: number[] = [];
  for (let i = 0; i < 5; i++) {
    const toM1 = await runStep("mod+shift+3", "cross-M1");
    const toM0 = await runStep("mod+shift+4", "cross-M0");
    crossSync.push(toM1.syncMs, toM0.syncMs);
    crossRender.push(toM1.renderMs, toM0.renderMs);
  }

  // 5 iterations of machine switch on home (M0 <-> M1).
  const machineSync: number[] = [];
  const machineRender: number[] = [];
  for (let i = 0; i < 5; i++) {
    const toM1 = await runStep("mod+shift+5", "machine-M1");
    const toM0 = await runStep("mod+shift+6", "machine-M0");
    machineSync.push(toM1.syncMs, toM0.syncMs);
    machineRender.push(toM1.renderMs, toM0.renderMs);
  }

  const report = {
    cold: {
      sameA: { syncMs: coldA.syncMs, renderMs: coldA.renderMs },
      sameB: { syncMs: coldB.syncMs, renderMs: coldB.renderMs },
      crossM1: { syncMs: coldM1.syncMs, renderMs: coldM1.renderMs },
    },
    sameMachineSwitch: {
      syncMs: summarize(sameSync),
      renderMs: summarize(sameRender),
    },
    crossMachineSessionSwitch: {
      syncMs: summarize(crossSync),
      renderMs: summarize(crossRender),
    },
    machineHomeSwitch: {
      syncMs: summarize(machineSync),
      renderMs: summarize(machineRender),
    },
  };
  console.log(`SWITCH_BENCH ${JSON.stringify(report)}`);
  expect(sameRender.length).toBe(10);
  expect(crossRender.length).toBe(10);
  expect(machineRender.length).toBe(10);
}, 180000);
