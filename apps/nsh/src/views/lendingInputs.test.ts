import { expect, test } from "nsh/test";
import { validLendingOffer } from "./lendingInputs.ts";

test("lending requires a recipient, an entry and a bounded whole-day duration", () => {
  expect(validLendingOffer("sam", ["sample/"], "7")).toBe(true);
  expect(validLendingOffer(" ", ["sample/"], "7")).toBe(false);
  expect(validLendingOffer("sam", [], "7")).toBe(false);
  for (const days of ["0", "367", "1.5", "", "NaN"]) {
    expect(validLendingOffer("sam", ["sample/"], days)).toBe(false);
  }
});
