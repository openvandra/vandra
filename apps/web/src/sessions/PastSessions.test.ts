import { describe, expect, it } from "vitest";
import { relative } from "./PastSessions.tsx";

describe("relative", () => {
  it("words how long ago, in the largest unit that fits", () => {
    const now = Date.UTC(2026, 10, 7);
    const words = (ms: number) => relative(now - ms, now, "en").replace(/\s/g, " ");
    expect(words(30_000)).toMatch("this minute");
    expect(words(5 * 60_000)).toBe("5 minutes ago");
    expect(words(3 * 3600_000)).toBe("3 hours ago");
    expect(words(2 * 86400_000)).toBe("2 days ago");
    expect(words(400 * 86400_000)).toBe("last year");
  });

  it("words a time past now, from a stale page or another clock, as now", () => {
    const now = Date.UTC(2026, 10, 7);
    expect(relative(now + 90_000, now, "en")).toMatch("this minute");
  });
});
