import { Failure } from "@openvandra/keywire/state";
import { expect, it } from "vitest";
import { uploadFailure } from "./uploadFailure.ts";

it("words a failure by its code, not keywire's message", () => {
  const full = new Failure("full", "the Node's disk has no room for this file");
  expect(uploadFailure(full, "studio")).toBe("Not enough space on studio");
  expect(uploadFailure(full)).toBe("Not enough space on the machine");
  expect(uploadFailure({ code: "lost", message: "big.iso" })).toBe("Attach big.iso again");
  expect(uploadFailure({ code: "invalid", message: "keywire: state invalid" })).toBeUndefined();
});
