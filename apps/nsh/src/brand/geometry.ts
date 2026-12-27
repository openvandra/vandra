// Both clients use the same deterministic, hand-drawn paths.
export {
  INK,
  PAPER,
  type Point,
  roundedRect,
  umbrella,
  wobble,
} from "../../../web/src/shared/doodle.ts";

// SVG pathLength=1, expressed in Canvas units. Doodle paths contain M/C/Z only.
export function pathLength(path: string): number {
  const values = path.match(/-?\d+(?:\.\d+)?/g)!.map(Number);
  let [x, y] = values;
  const [startX, startY] = values;
  let length = 0;
  for (let i = 2; i + 5 < values.length; i += 6) {
    const [a, b, c, d, endX, endY] = values.slice(i, i + 6);
    let previousX = x,
      previousY = y;
    for (let step = 1; step <= 32; step++) {
      const t = step / 32,
        u = 1 - t;
      const nextX = u ** 3 * x + 3 * u * u * t * a + 3 * u * t * t * c + t ** 3 * endX;
      const nextY = u ** 3 * y + 3 * u * u * t * b + 3 * u * t * t * d + t ** 3 * endY;
      length += Math.hypot(nextX - previousX, nextY - previousY);
      previousX = nextX;
      previousY = nextY;
    }
    x = endX;
    y = endY;
  }
  return length + (/[zZ]\s*$/.test(path) ? Math.hypot(startX - x, startY - y) : 0);
}
