import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { arrivedOf, caughtUp, groupCut, holdMs, type LogView, needsFill } from "./hooks.ts";

// Entries are one byte: 1 begins a group.
const starts = (e: Uint8Array) => e[0] === 1;
const entries = (...bytes: number[]) => bytes.map((b) => Uint8Array.of(b));

describe("needsFill", () => {
  const epoch = Uint8Array.of(7);

  it("reads back the latest entries once when they start within a group", () => {
    const view = { entries: entries(0, 1), base: 5000n, epoch };
    expect(needsFill(view, null, starts)).toBe(true);
    // Read back maxBack entries and still within the group: shown from there.
    const after = { entries: entries(0, 0, 1), base: 3000n, epoch };
    expect(needsFill(after, epoch, starts)).toBe(false);
  });

  it("reads back again for a log rewritten under a new epoch", () => {
    const view = { entries: entries(0), base: 10n, epoch: Uint8Array.of(8) };
    expect(needsFill(view, epoch, starts)).toBe(true);
  });

  it("leaves entries that start a group, the log's start, and logs without groups", () => {
    expect(needsFill({ entries: entries(1, 0), base: 10n, epoch }, null, starts)).toBe(false);
    expect(needsFill({ entries: entries(0), base: 0n, epoch }, null, starts)).toBe(false);
    expect(needsFill({ entries: [], base: 10n, epoch }, null, starts)).toBe(false);
    expect(needsFill({ entries: entries(0), base: 10n, epoch }, null, undefined)).toBe(false);
  });
});

describe("groupCut", () => {
  it("stops at a group start within what was read, not only at its first entry", () => {
    // Read back 0,1,0,0 before the view: the group starting at 1 is whole.
    expect(groupCut(entries(0, 1, 0, 0, 0), 4, 0, starts)).toBe(1);
    // Two asked for: the latest start that keeps two of them.
    expect(groupCut(entries(1, 0, 1, 0, 0), 4, 2, starts)).toBe(2);
    expect(groupCut(entries(1, 0, 0, 1, 0), 4, 2, starts)).toBe(0);
  });

  it("reads on while no start was read or fewer than wanted", () => {
    expect(groupCut(entries(0, 0, 0), 2, 0, starts)).toBe(-1);
    expect(groupCut(entries(1, 0), 1, 2, starts)).toBe(-1);
    expect(groupCut(entries(0, 0), 2, 2, undefined)).toBe(0);
  });
});

describe("arrivedOf", () => {
  const epoch = Uint8Array.of(7);
  it("knows how much of a tail has come only when the log holds more", () => {
    expect(arrivedOf({ entries: entries(0, 0), base: 10n, epoch }, 4)).toBe(0.5);
    // A log no longer than the tail starts at 0: its length is unknown.
    expect(arrivedOf({ entries: entries(0, 0), base: 0n, epoch }, 4)).toBeUndefined();
  });
});

describe("caughtUp", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });
  const epoch = Uint8Array.of(7);
  const follow = (from?: LogView) => {
    let view: LogView = from ?? { entries: [], base: 0n, epoch: new Uint8Array(0) };
    let shown = 0;
    const handler = caughtUp((next) => {
      view = next(view);
      shown++;
    }, from);
    return { handler, view: () => view, shown: () => shown };
  };

  it("shows a tail that comes in several batches once, when it is whole", () => {
    const f = follow();
    f.handler.reset?.(10n, epoch);
    f.handler.entries(10n, entries(1, 0), false);
    f.handler.entries(12n, entries(0), false);
    expect(f.shown()).toBe(0);
    f.handler.entries(13n, entries(1), true);
    expect(f.view()).toEqual({ entries: entries(1, 0, 0, 1), base: 10n, epoch });
    expect(f.shown()).toBe(1);
    // Caught up, each batch shows as it comes.
    f.handler.entries(14n, entries(0), true);
    f.handler.entries(15n, entries(0), false);
    expect(f.view().entries).toEqual(entries(1, 0, 0, 1, 0, 0));
    expect(f.shown()).toBe(3);
  });

  it("holds what was missed after the entries kept from before, and an empty log's reset", () => {
    const kept = { entries: entries(1), base: 4n, epoch };
    const f = follow(kept);
    f.handler.entries(5n, entries(0), false);
    expect(f.view()).toBe(kept);
    f.handler.entries(6n, entries(0), true);
    expect(f.view().entries).toEqual(entries(1, 0, 0));

    const empty = follow();
    empty.handler.reset?.(0n, epoch);
    empty.handler.entries(0n, [], true);
    expect(empty.view()).toEqual({ entries: [], base: 0n, epoch });
  });

  it("starts holding again when the log starts over", () => {
    const f = follow();
    f.handler.reset?.(0n, epoch);
    f.handler.entries(0n, entries(1), true);
    const other = Uint8Array.of(8);
    f.handler.reset?.(20n, other);
    f.handler.entries(20n, entries(1), false);
    expect(f.view().epoch).toBe(epoch);
    f.handler.entries(21n, entries(0), true);
    expect(f.view()).toEqual({ entries: entries(1, 0), base: 20n, epoch: other });
  });

  it("shows what a Node that never says synced sent, after the bound, and then each batch", () => {
    const f = follow();
    f.handler.reset?.(10n, epoch);
    f.handler.entries(10n, entries(1, 0), false);
    vi.advanceTimersByTime(holdMs / 2);
    f.handler.entries(12n, entries(0), false);
    expect(f.shown()).toBe(0);
    vi.advanceTimersByTime(holdMs / 2);
    expect(f.view()).toEqual({ entries: entries(1, 0, 0), base: 10n, epoch });
    f.handler.entries(13n, entries(1), false);
    expect(f.view().entries).toEqual(entries(1, 0, 0, 1));
    expect(f.shown()).toBe(2);
  });

  it("shows a tail synced on its third page within the bound once, whole", () => {
    const f = follow();
    vi.advanceTimersByTime(holdMs / 2);
    f.handler.reset?.(10n, epoch);
    f.handler.entries(10n, entries(1), false);
    vi.advanceTimersByTime(holdMs / 2);
    f.handler.entries(11n, entries(0), false);
    f.handler.entries(12n, entries(0), true);
    vi.advanceTimersByTime(holdMs * 2);
    expect(f.view().entries).toEqual(entries(1, 0, 0));
    expect(f.shown()).toBe(1);
  });

  it("leaves nothing to fire once closed", () => {
    const f = follow();
    f.handler.reset?.(0n, epoch);
    f.handler.entries(0n, entries(1), false);
    f.handler.close();
    expect(vi.getTimerCount()).toBe(0);
  });
});
