import { describe, expect, it } from "vitest";
import { axisMoney, ceiling } from "./DayChart.tsx";

describe("ceiling", () => {
  it("rounds an axis up to 1, 2 or 5 times a power of ten", () => {
    expect([0, 0.03, 1, 1.2, 3, 7, 91.27, 200].map(ceiling)).toEqual([
      1, 0.05, 1, 2, 5, 10, 100, 200,
    ]);
  });
});

describe("axisMoney", () => {
  it("gives every tick the digits the half needs, never rounding one", () => {
    const ticks = (top: number) => [0, top / 2, top].map(axisMoney(top));
    expect(ticks(0.001)).toEqual(["$0.0000", "$0.0005", "$0.0010"]);
    expect(ticks(0.005)).toEqual(["$0.0000", "$0.0025", "$0.0050"]);
    expect(ticks(1)).toEqual(["$0.00", "$0.50", "$1.00"]);
    expect(ticks(5)).toEqual(["$0.00", "$2.50", "$5.00"]);
    expect(ticks(200)).toEqual(["$0", "$100", "$200"]);
  });
});
