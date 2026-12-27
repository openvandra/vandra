import { create } from "@bufbuild/protobuf";
import { HourUsageSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import {
  axisCeiling,
  axisMoney,
  by,
  byDay,
  byProject,
  dayOf,
  daysBack,
  since,
  summarizeUsage,
  tokens,
} from "./usage.ts";

test("usage periods retain unpriced requests and group worktrees with their checkout", () => {
  const now = new Date(2026, 0, 3, 12).getTime();
  const hour = (offset: number, cwd: string, checkout: string, cost: number, unpriced: bigint) =>
    create(HourUsageSchema, {
      hourMs: BigInt(now - offset),
      cwd,
      checkout,
      usage: { cost, unpriced, requests: 1n, tokens: { input: 10n, output: 2n } },
    });
  const rows = [
    hour(1000, "~/code/app", "", 1, 1n),
    hour(86400000, "~/code/worktree", "~/code/app", 2, 0n),
    hour(35 * 86400000, "~/code/app", "", 9, 0n),
  ];
  const month = since(rows, daysBack(now, 29));
  expect(month.cost).toBe(3);
  expect(month.unpriced).toBe(1);
  expect(tokens(month)).toBe(24);
  expect(byProject(rows, daysBack(now, 29), new Set()).length).toBe(1);
  const days = byDay(rows, now, 2);
  expect(days[1].day).toBe(dayOf(now));
  expect(days[0].spent.cost).toBe(2);
});

test("chart ticks keep small costs distinct and use a clean ceiling", () => {
  const top = axisCeiling(0.003);
  expect(top).toBe(0.005);
  expect([0, top / 2, top].map(axisMoney(top))).toEqual(["$0.0000", "$0.0025", "$0.0050"]);
  expect(axisCeiling(0)).toBe(1);
  expect(axisCeiling(1.2)).toBe(2);
});

test("summarizeUsage matches individual aggregations in one pass across multiple sources", () => {
  const now = new Date(2026, 0, 20, 15, 30).getTime();
  const hour = (
    daysAgo: number,
    cwd: string,
    checkout: string,
    model: string,
    cost: number,
    unpriced = 0n,
  ) =>
    create(HourUsageSchema, {
      hourMs: BigInt(daysBack(now, daysAgo) + 3_600_000),
      agent: "claude",
      cwd,
      checkout,
      usage: { model, cost, unpriced, requests: 2n, tokens: { input: 100n, output: 50n } },
    });
  const looseA = new Set(["/work/sam"]);
  const looseB = new Set(["/scratch"]);
  const hoursA = [
    hour(0, "/code/a/app", "", "model-x", 4, 1n),
    hour(2, "/code/a/wt", "/code/a/app", "model-y", 6),
    hour(8, "/work/sam", "", "model-x", 5),
    hour(35, "/code/a/app", "", "model-x", 99),
  ];
  const hoursB = [hour(1, "/code/b/app", "", "model-y", 3), hour(10, "/scratch", "", "model-x", 2)];
  const all = [...hoursA, ...hoursB];
  const summary = summarizeUsage(
    [
      { key: "n1", name: "studio", hours: hoursA, loose: looseA },
      { key: "n2", name: "linux-box", hours: hoursB, loose: looseB },
    ],
    now,
  );
  const monthFrom = daysBack(now, 29);
  expect(summary.hasHours).toBe(true);
  expect(summary.sourceCount).toBe(2);
  expect(summary.totalCount).toBe(all.length);
  expect(summary.today).toEqual(since(all, dayOf(now)));
  expect(summary.week).toEqual(since(all, daysBack(now, 6)));
  expect(summary.month).toEqual(since(all, monthFrom));
  const expectedPrevWeek = since(all, daysBack(now, 13)).cost - since(all, daysBack(now, 6)).cost;
  expect(Math.abs(summary.prevWeekCost - expectedPrevWeek)).toBeLessThan(1e-6);
  expect(summary.models).toEqual(by(all, monthFrom, (h) => h.usage?.model ?? ""));
  expect(summary.days.map((d) => ({ day: d.day, cost: d.cost }))).toEqual(
    byDay(all, now, 30).map((d) => ({ day: d.day, cost: d.spent.cost })),
  );
  expect(summary.nodes.map((n) => [n.key, n.spent.cost])).toEqual([
    ["n1", 15],
    ["n2", 5],
  ]);
  expect(summary.projects.map((p) => [p.key, p.spent.cost])).toEqual([
    ["n1:/code/a/app", 10],
    ["n1:", 5],
    ["n2:/code/b/app", 3],
    ["n2:", 2],
  ]);
});
