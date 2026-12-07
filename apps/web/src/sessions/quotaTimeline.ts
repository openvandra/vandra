import { LimitKind, LimitStatus, type LimitWindow, type ProviderLimits } from "@vandra/app";

const HOUR = 3_600_000;
const DAY = 24 * HOUR;

// An axis runs from half its span before now to half after: now is its
// middle, on every axis.
export interface Axis {
  start: number;
  span: number;
}

export const weekAxis = (now: number): Axis => ({ start: now - 7 * DAY, span: 14 * DAY });
export const hourAxis = (now: number): Axis => ({ start: now - 5 * HOUR, span: 10 * HOUR });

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

// planWindows are a plan's weekly window and its five-hour one: of the
// weekly ones, the whole plan's before a model's.
export function planWindows(row: ProviderLimits | undefined): {
  week?: LimitWindow;
  fiveHour?: LimitWindow;
} {
  const windows = row?.windows ?? [];
  const week =
    windows.find((w) => w.kind === LimitKind.WEEK) ??
    windows.find((w) => w.kind === LimitKind.MODEL_WEEK);
  const fiveHour = windows.find((w) => w.kind === LimitKind.FIVE_HOUR);
  return { ...(week && { week }), ...(fiveHour && { fiveHour }) };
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

// Tick is a mark on an axis, at a fraction of it.
export interface Tick {
  at: number;
  ms: number;
}

// Steps marks may be apart, fewest first: in days, or in hours.
const steps = { days: [1, 2, 4, 7], hours: [1, 2, 5] };

// ticks are an axis's marks, from a whole day or hour, local time, as
// many as fit on width pixels with labels label pixels wide: none so near
// an end that it would be cut off, nor so near the middle that now's line
// would cross it.
export function ticks(axis: Axis, unit: "days" | "hours", width: number, label: number): Tick[] {
  const length = unit === "days" ? DAY : HOUR;
  // A label's width and a gap as wide as half of one.
  const room = label * 1.5;
  const every =
    steps[unit].find((n) => ((n * length) / axis.span) * width >= room) ??
    steps[unit][steps[unit].length - 1]!;
  const first = new Date(axis.start);
  if (unit === "days") first.setHours(0, 0, 0, 0);
  else first.setMinutes(0, 0, 0);
  const fits = (ms: number) => {
    const x = at(axis, ms) * width;
    return (
      x >= label / 2 && x <= width - label / 2 && Math.abs(x - width / 2) >= room / 2 + label / 4
    );
  };
  // Of the ways to start, the one that keeps most labels clear.
  let out: Tick[] = [];
  for (let phase = 0; phase < every; phase++) {
    const marks: Tick[] = [];
    const ms = new Date(first);
    if (unit === "days") ms.setDate(ms.getDate() + phase);
    else ms.setHours(ms.getHours() + phase);
    while (ms.getTime() <= axis.start + axis.span) {
      if (fits(ms.getTime())) marks.push({ at: at(axis, ms.getTime()), ms: ms.getTime() });
      if (unit === "days") ms.setDate(ms.getDate() + every);
      else ms.setHours(ms.getHours() + every);
    }
    if (marks.length > out.length) out = marks;
  }
  return out;
}
