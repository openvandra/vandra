import { expect, it } from "vitest";
import { linkLoss } from "./retries.ts";

it("shows keywire's failed attempt count while waiting and clears it when connected", () => {
  expect(linkLoss("waiting", 0)).toBeUndefined();
  expect(linkLoss("waiting", 2)).toEqual({ attempt: 2 });
  expect(linkLoss("connected", 2)).toBeUndefined();
});
it("is offline once the remote closes or the share ends", () => {
  expect(linkLoss("closed", 0)).toBe("offline");
  expect(linkLoss("ended", 3)).toBe("offline");
});
