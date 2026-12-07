import { create } from "@bufbuild/protobuf";
import { LimitKind, LimitWindowSchema } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { bar, hourAxis, ticks, weekAxis } from "./quotaTimeline.ts";

const HOUR = 3_600_000;
const now = Date.UTC(2026, 0, 10, 12);

describe("bar", () => {
  it("places a window from its reset back by its length, filled by its use", () => {
    const window = create(LimitWindowSchema, {
      kind: LimitKind.FIVE_HOUR,
      usedFraction: 0.5,
      resetsAtMs: BigInt(now + 2 * HOUR),
    });
    // Started 3h ago, on a 10h axis centred on now.
    expect(bar(window, hourAxis(now), now)).toEqual({
      from: 0.2,
      to: 0.7,
      fill: 0.45,
      next: { from: 0.7, to: 1 },
    });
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

describe("ticks", () => {
  it("thins labels to the room there is, none on now's line or cut off", () => {
    for (const width of [240, 420, 600]) {
      for (const [axis, unit] of [
        [weekAxis(now), "days"],
        [hourAxis(now), "hours"],
      ] as const) {
        const xs = ticks(axis, unit, width, 40).map((t) => t.at * width);
        expect(xs.length).toBeGreaterThan(1);
        for (const [i, x] of xs.entries()) {
          expect(Math.abs(x - width / 2)).toBeGreaterThanOrEqual(30);
          expect(x).toBeGreaterThanOrEqual(20);
          expect(x).toBeLessThanOrEqual(width - 20);
          if (i > 0) expect(x - xs[i - 1]!).toBeGreaterThanOrEqual(60);
        }
      }
    }
  });
});
