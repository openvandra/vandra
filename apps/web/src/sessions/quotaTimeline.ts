import { LimitKind, LimitStatus, type LimitWindow, type ProviderLimits } from "@vandra/app";

const HOUR = 3_600_000;
const DAY = 24 * HOUR;

// An axis is CELLS days or CELLS hours, a cell each, now at its middle:
// a day of the one as wide as an hour of the other, so that their cells,
// and now, line up.
export interface Axis {
  start: number;
  span: number;
}

export const CELLS = 14;
const before = CELLS / 2;

export const weekAxis = (now: number): Axis => ({ start: now - before * DAY, span: CELLS * DAY });

export const hourAxis = (now: number): Axis => ({
  start: now - before * HOUR,
  span: CELLS * HOUR,
});

// at is where time ms is on axis, from 0 to 1, held to its ends.
export const at = (axis: Axis, ms: number) =>
  Math.min(1, Math.max(0, (ms - axis.start) / axis.span));

// windowLength is how long a window of kind lasts; undefined for one
// whose length is not known.
export function windowLength(kind: LimitKind): number | undefined {
  switch (kind) {
    case LimitKind.FIVE_HOUR:
      return 5 * HOUR;
    case LimitKind.WEEK:
    case LimitKind.MODEL_WEEK:
      return 7 * DAY;
    default:
      return undefined;
  }
}

// PlanGroup is an allowance of a plan, with its weekly window and its
// five-hour one: the plan's own, group "", or one of several it meters
// apart, as agy's model groups.
export interface PlanGroup {
  group: string;
  week?: LimitWindow;
  fiveHour?: LimitWindow;
}

// planGroups are a plan's metered allowances, its own first, then its groups in
// the order they were said. Of the weekly windows of each, the whole
// allowance's comes before a model's.
export function planGroups(row: ProviderLimits | undefined): PlanGroup[] {
  const windows = row?.windows ?? [];
  const groups = [...new Set(windows.map((w) => w.group))].sort(
    (a, b) => Number(a !== "") - Number(b !== ""),
  );
  return groups
    .map((group) => {
      const own = windows.filter((w) => w.group === group);
      const week =
        own.find((w) => w.kind === LimitKind.WEEK) ??
        own.find((w) => w.kind === LimitKind.MODEL_WEEK);
      const fiveHour = own.find((w) => w.kind === LimitKind.FIVE_HOUR);
      return { group, ...(week && { week }), ...(fiveHour && { fiveHour }) };
    })
    .filter((g) => g.week || g.fiveHour);
}

// Bar is a window on an axis, as fractions of it: the current window from
// its start to its reset, filled by what is used, then the next one.
export interface Bar {
  from: number;
  to: number;
  // fill is where the used part ends.
  fill: number;
  // next is the window after the reset, to the end of the axis or of it.
  next?: { from: number; to: number };
}

// bar is window on axis, or undefined while no window runs: none was
// seen, its reset is unknown or has passed (a passed reset says nothing
// until the window is seen again).
export function bar(window: LimitWindow | undefined, axis: Axis, now: number): Bar | undefined {
  if (!window) return undefined;
  const length = windowLength(window.kind);
  const reset = Number(window.resetsAtMs);
  if (length === undefined || reset === 0 || reset <= now) return undefined;
  const start = reset - length;
  const used = Math.min(1, Math.max(0, window.usedFraction ?? 0));
  const from = at(axis, start);
  const to = at(axis, reset);
  const nextTo = at(axis, reset + length);
  return {
    from,
    to,
    fill: at(axis, start + used * length),
    ...(nextTo > to ? { next: { from: to, to: nextTo } } : {}),
  };
}

export type Tone = "default" | "warning" | "destructive";

// tone is how near its limit a window is, as the agent said.
export const tone = (window: LimitWindow): Tone =>
  window.status === LimitStatus.REACHED
    ? "destructive"
    : window.status === LimitStatus.WARNING
      ? "warning"
      : "default";

// Tick is a mark on the axes, at a fraction of them: so many cells, days
// or hours, from now.
export interface Tick {
  at: number;
  cells: number;
}

// ticks are the axes' labelled cells, now's and every so many either side
// of it, as many as fit on width pixels with labels label pixels wide:
// none so near an end that it would be cut off.
export function ticks(width: number, label: number): Tick[] {
  // A label's width and a gap as wide as half of one.
  const room = label * 1.5;
  const cell = width / CELLS;
  const every = [1, 2, 3, 4, 7].find((n) => n * cell >= room) ?? CELLS;
  const out: Tick[] = [];
  for (let k = before % every; k <= CELLS; k += every) {
    const x = k * cell;
    if (x < label / 2 || x > width - label / 2) continue;
    out.push({ at: k / CELLS, cells: k - before });
  }
  return out;
}

// boundaries are where each cell after the first begins, as fractions:
// the days or hours a window is counted by.
export const boundaries = (): number[] =>
  Array.from({ length: CELLS - 1 }, (_, i) => (i + 1) / CELLS);
