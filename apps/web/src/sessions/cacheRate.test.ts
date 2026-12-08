import { create } from "@bufbuild/protobuf";
import { CacheSlotSchema } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { rewrite, slotWindows } from "./cacheRate.ts";

const now = Date.UTC(2026, 0, 2, 12, 5);
const slot = (minutesAgo: number, read: number, write: number) =>
  create(CacheSlotSchema, {
    startMs: BigInt(now - minutesAgo * 60_000),
    cache: { requests: 1n, cacheRead: BigInt(read), cacheWrite: BigInt(write) },
  });

describe("cache rewrite rate", () => {
  it("flags a replaced run's rewrite in the last hour, not the healthy day around it", () => {
    const { hour, day } = slotWindows(
      [
        slot(25 * 60, 0, 50_000_000),
        slot(5 * 60, 9_000_000, 300_000),
        slot(65, 1, 1),
        slot(5, 840_000, 160_000),
      ],
      now,
    );
    expect(hour.requests).toBe(2);
    expect(rewrite(hour)).toMatchObject({ kind: "high" });
    expect(day.requests).toBe(3);
    expect(rewrite(day)).toMatchObject({ kind: "ok" });
  });

  it("judges the threshold and too little traffic", () => {
    expect(rewrite({ requests: 3, read: 90_000, write: 10_000 })).toEqual({
      kind: "ok",
      rate: 0.1,
    });
    expect(rewrite({ requests: 3, read: 89_000, write: 11_000 }).kind).toBe("high");
    expect(rewrite({ requests: 1, read: 10_000, write: 40_000 }).kind).toBe("little");
    expect(rewrite({ requests: 1, read: 0, write: 0 }).kind).toBe("none");
  });
});
