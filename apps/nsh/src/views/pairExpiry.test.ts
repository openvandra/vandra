import { expect, test } from "nsh/test";
import { pairExpiryTime } from "./pairExpiry.ts";

test("pairing expiry uses a short clock for today and a date for another day", () => {
  const now = new Date(2025, 0, 4, 12, 0).getTime();
  const today = new Date(2025, 0, 4, 13, 23).getTime();
  const later = new Date(2025, 0, 5, 13, 23).getTime();
  expect(pairExpiryTime(today, now, "en-US")).toBe("1:23 PM");
  expect(pairExpiryTime(today, now, "en")).toBe("1:23 PM");
  expect(pairExpiryTime(later, now, "en-US")).toBe("Jan 5, 1:23 PM");
});
