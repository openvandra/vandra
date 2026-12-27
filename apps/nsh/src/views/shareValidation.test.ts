import { create } from "@bufbuild/protobuf";

import { ItemSchema, ShareLevel } from "@vandra/app";
import { expect, test } from "nsh/test";
import {
  selectedShareIds,
  shareDay,
  shareValidation,
  toggleShareSelection,
} from "./shareValidation.ts";

test("elevated shares must be whole and expire within seven days", () => {
  const now = 1000000;
  expect(
    shareValidation(ShareLevel.VIEW, 0n, { kind: "pick", ids: ["message"] }, now),
  ).toBeUndefined();
  expect(shareValidation(ShareLevel.MESSAGE, 0n, { kind: "pick", ids: ["message"] }, now)).toBe(
    "share.wholeRequired",
  );
  expect(shareValidation(ShareLevel.APPROVE, 0n, { kind: "whole" }, now)).toBe(
    "share.invalidExpiry",
  );
  expect(
    shareValidation(ShareLevel.MANAGE, BigInt(now + 8 * shareDay), { kind: "whole" }, now),
  ).toBe("share.invalidExpiry");
  expect(
    shareValidation(ShareLevel.APPROVE, BigInt(now + 7 * shareDay), { kind: "whole" }, now),
  ).toBeUndefined();
});

test("selection respects transcript order and bounds picked messages", () => {
  const items = ["a", "b", "c"].map((id) =>
    create(ItemSchema, { id, kind: { case: "user", value: { text: id } } }),
  );
  expect(selectedShareIds(items, ["c", "a"], "range")).toEqual(["a", "b", "c"]);
  expect(selectedShareIds(items, ["c", "a"], "pick")).toEqual(["a", "c"]);
  const full = Array.from({ length: 512 }, (_, i) => String(i));
  expect(toggleShareSelection(full, "next", "pick")).toHaveLength(512);
  expect(toggleShareSelection(["a", "b"], "c", "range")).toEqual(["a", "c"]);
});
