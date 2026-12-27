// Opt-in synthetic fixture diagnostics; only bounded numeric aggregates are retained.
let enabled = false;
let generation = 0;
let receipt: { calls: number; first: number; last: number } | undefined;
export const subscriberStages = [
  "subscriber0",
  "subscriber1",
  "subscriber2",
  "subscriber3",
  "subscriber4",
  "subscriber5",
  "subscriber6",
  "subscriber7",
] as const;
type Stage =
  | (typeof subscriberStages)[number]
  | "projection"
  | "uiPublish"
  | "transcriptMerge"
  | "transcriptAppend"
  | "decode"
  | "liveDecodeApply"
  | "nativeFrame"
  | "fixtureStorage"
  | "snapshotBuild";
let values: Partial<Record<Stage, { calls: number; ms: number; max: number }>> = {};
export function resetProfile() {
  enabled = true;
  values = {};
  receipt = undefined;
  generation++;
}
export function profileValues() {
  return {
    ...values,
    ...(receipt
      ? { networkReceive: { calls: receipt.calls, spanMs: receipt.last - receipt.first } }
      : {}),
  };
}
export function measured<T>(stage: Stage, fn: () => T): T {
  if (!enabled) return fn();
  const start = performance.now();
  try {
    return fn();
  } finally {
    const ms = performance.now() - start;
    values[stage] ??= { calls: 0, ms: 0, max: 0 };
    const value = values[stage];
    value.calls++;
    value.ms += ms;
    value.max = Math.max(value.max, ms);
  }
}

export function profileReceive() {
  if (!enabled) return;
  const now = performance.now();
  receipt ??= { calls: 0, first: now, last: now };
  receipt.calls++;
  receipt.last = now;
}
let framePending = false;
export function profileFrame() {
  if (!enabled || framePending) return;
  framePending = true;
  const current = generation;
  const start = performance.now();
  requestAnimationFrame(() => {
    framePending = false;
    if (current !== generation) return;
    const ms = performance.now() - start;
    values.nativeFrame ??= { calls: 0, ms: 0, max: 0 };
    const value = values.nativeFrame;
    value.calls++;
    value.ms += ms;
    value.max = Math.max(value.max, ms);
  });
}

export async function measuredAsync<T>(stage: Stage, fn: () => Promise<T>): Promise<T> {
  if (!enabled) return fn();
  const current = generation;
  const start = performance.now();
  try {
    return await fn();
  } finally {
    if (current === generation) {
      const ms = performance.now() - start;
      values[stage] ??= { calls: 0, ms: 0, max: 0 };
      const value = values[stage];
      value.calls++;
      value.ms += ms;
      value.max = Math.max(value.max, ms);
    }
  }
}
