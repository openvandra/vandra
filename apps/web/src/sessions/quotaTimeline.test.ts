import { create } from "@bufbuild/protobuf";
import { LimitKind, LimitWindowSchema, ProviderLimitsSchema } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { at, bar, hourAxis, planGroups, ticks, weekAxis } from "./quotaTimeline.ts";

const HOUR = 3_600_000;
const now = Date.UTC(2026, 0, 10, 12);

describe("bar", () => {
  it("places a window from its reset back by its length, filled by its use", () => {
    const window = create(LimitWindowSchema, {
      kind: LimitKind.FIVE_HOUR,
      usedFraction: 0.5,
      resetsAtMs: BigInt(now + 2 * HOUR),
    });
    // Started 3h ago, on fourteen hours from seven before now.
    const b = bar(window, hourAxis(now), now)!;
    expect(b.from).toBeCloseTo(4 / 14);
    expect(b.to).toBeCloseTo(9 / 14);
    expect(b.fill).toBeCloseTo(6.5 / 14);
    expect(b.next).toEqual({ from: b.to, to: 1 });
  });

  it("shows no window whose reset is unknown or has passed", () => {
    const window = (resetsAtMs: number) =>
      create(LimitWindowSchema, {
        kind: LimitKind.WEEK,
        usedFraction: 0.2,
        resetsAtMs: BigInt(resetsAtMs),
      });
    expect(bar(window(0), weekAxis(now), now)).toBeUndefined();
    expect(bar(window(now - HOUR), weekAxis(now), now)).toBeUndefined();
    expect(
      bar(
        create(LimitWindowSchema, { kind: LimitKind.OTHER, resetsAtMs: BigInt(now + HOUR) }),
        weekAxis(now),
        now,
      ),
    ).toBeUndefined();
  });
});

describe("axes", () => {
  it("put now at the middle of both, whatever the hour", () => {
    for (const ms of [now, now + 37 * 60_000, now + 13 * HOUR + 5 * 60_000]) {
      expect(at(weekAxis(ms), ms)).toBe(0.5);
      expect(at(hourAxis(ms), ms)).toBe(0.5);
    }
  });

  it("label now and cells either side of it, as many as fit, none cut off", () => {
    for (const width of [240, 420, 600]) {
      const marks = ticks(width, 40);
      expect(marks.map((t) => t.cells)).toContain(0);
      expect(marks.length).toBeGreaterThan(1);
      expect(marks.map((t) => 0 - t.cells || 0).reverse()).toEqual(marks.map((t) => t.cells));
      for (const [i, t] of marks.entries()) {
        expect(t.at * width).toBeGreaterThanOrEqual(20);
        expect(t.at * width).toBeLessThanOrEqual(width - 20);
        if (i > 0) expect((t.at - marks[i - 1]!.at) * width).toBeGreaterThanOrEqual(59.9);
      }
    }
  });
});

describe("planGroups", () => {
  it("gives each allowance its windows, the plan's own first, unmetered ones left out", () => {
    const w = (id: string, group: string, kind: LimitKind) =>
      create(LimitWindowSchema, { id, group, kind });
    const row = create(ProviderLimitsSchema, {
      windows: [
        w("gemini-weekly", "Gemini Models", LimitKind.WEEK),
        w("gemini-5h", "Gemini Models", LimitKind.FIVE_HOUR),
        w("3p-5h", "Claude and GPT models", LimitKind.FIVE_HOUR),
        w("other", "Other", LimitKind.OTHER),
        w("opus", "", LimitKind.MODEL_WEEK),
        w("week", "", LimitKind.WEEK),
      ],
    });
    expect(planGroups(row).map((g) => [g.group, g.week?.id, g.fiveHour?.id])).toEqual([
      ["", "week", undefined],
      ["Gemini Models", "gemini-weekly", "gemini-5h"],
      ["Claude and GPT models", undefined, "3p-5h"],
    ]);
    expect(planGroups(undefined)).toEqual([]);
  });
});
