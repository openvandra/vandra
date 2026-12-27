import { expect, test } from "nsh/test";
import { exitAddresses } from "./exitInputs.ts";

test("Exit addresses are split and bounded before submission", () => {
  expect(exitAddresses(" linux-box:7879, example.com:443 ")).toEqual([
    "linux-box:7879",
    "example.com:443",
  ]);
  expect(exitAddresses("")).toEqual([]);
  expect(exitAddresses(Array(17).fill("example.com:443").join(","))).toBeUndefined();
  expect(exitAddresses("x".repeat(1025))).toBeUndefined();
});
