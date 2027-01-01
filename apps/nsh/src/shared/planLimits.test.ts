import { create } from "@bufbuild/protobuf";
import { LimitKind, LimitStatus, LimitWindowSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { languagePreference } from "../language.ts";
import {
  limitReset,
  limitResetCountdown,
  limitResetDetail,
  partitionGroupWindows,
  windowGroups,
} from "./planLimits.ts";

const now = Date.UTC(2030, 0, 1, 10, 0, 0);

test("windowGroups clusters windows by group in appearance order with ungrouped first", () => {
  const windows = [
    create(LimitWindowSchema, { id: "g-5h", group: "Gemini Models", kind: LimitKind.FIVE_HOUR }),
    create(LimitWindowSchema, { id: "plain", group: "", kind: LimitKind.WEEK }),
    create(LimitWindowSchema, {
      id: "c-5h",
      group: "Claude and GPT models",
      kind: LimitKind.FIVE_HOUR,
    }),
    create(LimitWindowSchema, { id: "g-w", group: "Gemini Models", kind: LimitKind.WEEK }),
  ];

  const grouped = windowGroups(windows);
  expect(grouped.map((g) => [g.group, g.windows.map((w) => w.id)])).toEqual([
    ["", ["plain"]],
    ["Gemini Models", ["g-5h", "g-w"]],
    ["Claude and GPT models", ["c-5h"]],
  ]);
});

test("partitionGroupWindows keeps unmetered exhausted windows inside their group unless reset passed", () => {
  const activeExhausted = create(LimitWindowSchema, {
    id: "ex-active",
    group: "Gemini Models",
    status: LimitStatus.REACHED,
    resetsAtMs: BigInt(now + 60 * 60_000),
  });
  const passedExhausted = create(LimitWindowSchema, {
    id: "ex-passed",
    group: "Gemini Models",
    status: LimitStatus.REACHED,
    resetsAtMs: BigInt(now - 60_000),
  });
  const metered = create(LimitWindowSchema, {
    id: "metered",
    group: "Gemini Models",
    usedFraction: 0.4,
    resetsAtMs: BigInt(now + 120 * 60_000),
  });

  const { exhausted, metered: rest } = partitionGroupWindows(
    [activeExhausted, passedExhausted, metered],
    now,
  );
  expect(exhausted.map((w) => w.id)).toEqual(["ex-active"]);
  expect(rest.map((w) => w.id)).toEqual(["ex-passed", "metered"]);
});

test("limitResetDetail pairs localized countdown with local clock time and omits unknown resets", () => {
  const active = create(LimitWindowSchema, {
    id: "w1",
    usedFraction: 0.25,
    resetsAtMs: BigInt(now + 150 * 60_000),
  });
  const unknownReset = create(LimitWindowSchema, {
    id: "w2",
    usedFraction: 0,
    resetsAtMs: 0n,
  });
  const passed = create(LimitWindowSchema, {
    id: "w3",
    usedFraction: 0.5,
    resetsAtMs: BigInt(now - 60_000),
  });

  const previous = languagePreference();
  try {
    languagePreference.set("en");
    const enAt = limitReset(active.resetsAtMs, now, "en");
    expect(limitResetCountdown(active.resetsAtMs, now)).toBe("in 2h 30m");
    expect(limitResetDetail(active, now, true, "en")).toBe(`in 2h 30m · ${enAt}`);
    expect(limitResetDetail(active, now, false, "en")).toBe(`in 2h 30m · Resets ${enAt}`);
    expect(limitResetDetail(unknownReset, now, true, "en")).toBe(undefined);
    expect(limitResetDetail(unknownReset, now, false, "en")).toBe(undefined);
    expect(limitResetCountdown(passed.resetsAtMs, now)).toBe(undefined);
    expect(limitResetDetail(passed, now, true, "en")).toBe(
      limitReset(passed.resetsAtMs, now, "en"),
    );

    languagePreference.set("zh-Hans");
    const zhAt = limitReset(active.resetsAtMs, now, "zh-Hans");
    expect(limitResetCountdown(active.resetsAtMs, now)).toBe("2 小时 30 分钟后");
    expect(limitResetDetail(active, now, true, "zh-Hans")).toBe(`2 小时 30 分钟后 · ${zhAt}`);
    expect(limitResetDetail(active, now, false, "zh-Hans")).toBe(
      `2 小时 30 分钟后 · 重置时间：${zhAt}`,
    );

    languagePreference.set("ja");
    expect(limitResetCountdown(active.resetsAtMs, now)).toBe("2時間 30分後");

    languagePreference.set("ko");
    expect(limitResetCountdown(active.resetsAtMs, now)).toBe("2시간 30분 후");
  } finally {
    languagePreference.set(previous);
  }
});
