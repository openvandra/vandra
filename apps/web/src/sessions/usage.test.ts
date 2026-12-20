import { create } from "@bufbuild/protobuf";
import { HourUsageSchema } from "@vandra/app";
import { describe, expect, it } from "vitest";
import {
  by,
  byDay,
  byProject,
  dayOf,
  daysBack,
  money,
  names,
  percent,
  share,
  since,
  total,
} from "./usage.ts";

const hour = (at: Date, model: string, cost: number, input = 1) =>
  create(HourUsageSchema, {
    hourMs: BigInt(at.getTime()),
    agent: "claude",
    cwd: "/p",
    usage: { model, requests: 1n, tokens: { input: BigInt(input) }, cost, unpriced: 0n },
  });

describe("usage", () => {
  const now = new Date(2026, 10, 7, 15, 30).getTime();
  const today = new Date(2026, 10, 7, 9);
  const yesterday = new Date(2026, 10, 6, 23);
  const lastMonth = new Date(2026, 9, 1, 12);
  const hours = [
    hour(today, "a", 1),
    hour(today, "b", 2),
    hour(yesterday, "a", 4),
    hour(lastMonth, "a", 8),
  ];

  it("sums from a local day on", () => {
    expect(dayOf(now)).toBe(new Date(2026, 10, 7).getTime());
    expect(daysBack(now, 1)).toBe(new Date(2026, 10, 6).getTime());
    expect(since(hours, dayOf(now)).cost).toBe(3);
    expect(since(hours, daysBack(now, 6)).cost).toBe(7);
    expect(since(hours, daysBack(now, 6)).requests).toBe(3);
  });

  it("sums every day to today, oldest first, and by a key, costliest first", () => {
    const days = byDay(hours, now, 3);
    expect(days.map((d) => [d.day, d.spent.cost])).toEqual([
      [new Date(2026, 10, 5).getTime(), 0],
      [new Date(2026, 10, 6).getTime(), 4],
      [new Date(2026, 10, 7).getTime(), 3],
    ]);
    expect(by(hours, 0, (h) => h.usage?.model ?? "").map((m) => [m.key, m.spent.cost])).toEqual([
      ["a", 13],
      ["b", 2],
    ]);
  });

  it("puts what was spent in no project together, not by its directory", () => {
    const at = (cwd: string, cost: number) =>
      create(HourUsageSchema, { ...hour(today, "a", cost), cwd });
    const spent = byProject(
      [at("/p", 1), at("/scratch/a1", 2), at("/scratch/b2", 3), at("/home", 4)],
      0,
      new Set(["/scratch/a1", "/scratch/b2", "/home"]),
    );
    expect(spent.map((p) => [p.key, p.spent.cost])).toEqual([
      ["", 9],
      ["/p", 1],
    ]);
  });

  it("totals a session's models", () => {
    const t = total(hours.flatMap((h) => (h.usage ? [h.usage] : [])));
    expect([t.cost, t.input, t.requests]).toEqual([15, 4, 4]);
  });

  it("sums the requests not priced by why, unknown where an hour gives none", () => {
    const hourOf = (why: { endpoint?: bigint; speed?: bigint } | undefined, unpriced: bigint) =>
      create(HourUsageSchema, {
        hourMs: BigInt(today.getTime()),
        usage: { model: "m", requests: 4n, cost: 2, estimated: 1.5, unpriced, why },
      });
    const s = since(
      [hourOf({ endpoint: 2n }, 3n), hourOf({ speed: 1n }, 1n), hourOf(undefined, 2n)],
      0,
    );
    expect([s.unpriced, s.estimated]).toEqual([6, 4.5]);
    expect(s.why).toEqual({ endpoint: 2, cacheLifetime: 0, speed: 1, model: 1, unknown: 2 });
  });

  it("says how full a context is, if its window is known", () => {
    expect(share(50n, 200n)).toBe(0.25);
    expect(share(500n, 200n)).toBe(1);
    expect(share(50n, 0n)).toBeUndefined();
    expect(share(0n, 200n)).toBeUndefined();
    expect(percent(0.001)).toBe(`<${percent(0.01)}`);
  });

  it("names directories by as much of their path as tells them apart", () => {
    const n = names(["/w/a/src", "/w/b/src", "/w/vandra", "/", "/x/a/src/"]);
    expect([...n.values()]).toEqual(["w/a/src", "b/src", "vandra", "/", "x/a/src"]);
  });

  it("shows money to the cent, a little as under one, not as nothing", () => {
    expect(money(0.004)).toBe(`<${money(0.01)}`);
    expect([money(0.5), money(12)]).toEqual(["$0.50", "$12.00"]);
    expect(money(0)).not.toContain("<");
  });
});
