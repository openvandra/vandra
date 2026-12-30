// Hand-drawn shapes: lines traced through points with a slight, seeded
// wobble, so the same seed always draws the same line and a few seeds of one
// shape can be swapped to make it boil.

export type Point = [number, number];

function random(seed: number): () => number {
  let x = seed * 9301 + 49297;
  return () => {
    x = (x * 9301 + 49297) % 233280;
    return x / 233280;
  };
}

const f = (v: number) => +v.toFixed(1);

// wobble draws a closed smooth line through pts, each moved by up to amp/2.
export function wobble(pts: Point[], seed: number, amp: number): string {
  const r = random(seed);
  const p = pts.map(([x, y]): Point => [x + (r() - 0.5) * amp, y + (r() - 0.5) * amp]);
  const n = p.length;
  const at = (i: number) => p[(i + n) % n]!;
  let d = `M${f(p[0]![0])} ${f(p[0]![1])}`;
  for (let i = 0; i < n; i++) {
    const [p0, p1, p2, p3] = [at(i - 1), at(i), at(i + 1), at(i + 2)];
    d += `C${f(p1[0] + (p2[0] - p0[0]) / 6)} ${f(p1[1] + (p2[1] - p0[1]) / 6)} ${f(p2[0] - (p3[0] - p1[0]) / 6)} ${f(p2[1] - (p3[1] - p1[1]) / 6)} ${f(p2[0])} ${f(p2[1])}`;
  }
  return `${d}Z`;
}

// The canopy seen from above: eight tips on a circle of radius 100, each pair
// joined by an arc of radius 125 that sags inward.
function edge(k: number, per = 6): Point[] {
  const R = 100;
  const rad = 125;
  const half = (22.5 * Math.PI) / 180;
  const mid = (k * 45 * Math.PI) / 180;
  const cd = R * Math.cos(half) + Math.sqrt(rad * rad - (R * Math.sin(half)) ** 2);
  const cx = Math.sin(mid) * cd;
  const cy = -Math.cos(mid) * cd;
  const a0 = Math.atan2(-Math.cos(mid - half) * R - cy, Math.sin(mid - half) * R - cx);
  const a1 = Math.atan2(-Math.cos(mid + half) * R - cy, Math.sin(mid + half) * R - cx);
  let da = a1 - a0;
  if (da > Math.PI) da -= 2 * Math.PI;
  if (da < -Math.PI) da += 2 * Math.PI;
  return Array.from({ length: per }, (_, j): Point => {
    const a = a0 + (da * j) / per;
    return [cx + Math.cos(a) * rad, cy + Math.sin(a) * rad];
  });
}

const along = (p: Point, ts: number[]) => ts.map((t): Point => [p[0] * t, p[1] * t]);

// A panel: ribs from the centre, kept straight by points along them, and the
// canopy's edge between.
function panel(k: number): Point[] {
  const a = edge(k);
  const end = edge((k + 1) % 8)[0]!;
  return [[0, 0], ...along(a[0]!, [0.3, 0.6, 0.85]), ...a, end, ...along(end, [0.85, 0.6, 0.3])];
}

export type Umbrella = { outline: string; panels: string[] };

const drawn = new Map<string, Umbrella>();

// umbrella is the mark centred on 0,0: its outline and its four ink panels.
export function umbrella(seed = 11, amp = 3): Umbrella {
  const key = `${seed}:${amp}`;
  let u = drawn.get(key);
  if (!u) {
    const outline = wobble(
      [0, 1, 2, 3, 4, 5, 6, 7].flatMap((k) => edge(k)),
      seed,
      amp,
    );
    u = { outline, panels: [0, 2, 4, 6].map((k) => wobble(panel(k), seed + k, amp)) };
    drawn.set(key, u);
  }
  return u;
}

// roundedRect is the outline of a w by h box with corners of radius r,
// centred on 0,0, with points along its sides to keep them straight.
export function roundedRect(w: number, h: number, r: number, per = 4): Point[] {
  const pts: Point[] = [];
  const corner = (cx: number, cy: number, a0: number) => {
    for (let j = 0; j < per; j++) {
      const a = a0 + (j / per) * (Math.PI / 2);
      pts.push([cx + Math.cos(a) * r, cy + Math.sin(a) * r]);
    }
  };
  corner(w / 2 - r, -h / 2 + r, -Math.PI / 2);
  corner(w / 2 - r, h / 2 - r, 0);
  corner(-w / 2 + r, h / 2 - r, Math.PI / 2);
  corner(-w / 2 + r, -h / 2 + r, Math.PI);
  return pts.flatMap((p, i) => {
    const n = pts[(i + 1) % pts.length]!;
    const steps = Math.max(1, Math.round(Math.hypot(n[0] - p[0], n[1] - p[1]) / 24));
    return Array.from(
      { length: steps },
      (_, k): Point => [p[0] + ((n[0] - p[0]) * k) / steps, p[1] + ((n[1] - p[1]) * k) / steps],
    );
  });
}

export const INK = "#26231F";
export const PAPER = "#F2EBDD";
