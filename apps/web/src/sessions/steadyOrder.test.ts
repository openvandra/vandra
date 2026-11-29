import { describe, expect, it } from "vitest";
import { steadyOrder } from "./steadyOrder.ts";

describe("steadyOrder", () => {
  it("keeps rows in place as their order changes, new ones first, gone ones out", () => {
    expect(steadyOrder(["a", "b", "c"], ["c", "a", "b"])).toEqual(["a", "b", "c"]);
    expect(steadyOrder(["a", "b", "c"], ["c", "d", "a"])).toEqual(["d", "a", "c"]);
  });
});
