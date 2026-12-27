import { create } from "@bufbuild/protobuf";
import { ElsewhereSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { ownModelUnavailable } from "./own-model.ts";

test("disabled own configuration blocks default sends, not explicit providers or remote sessions", () => {
  expect(ownModelUnavailable({ ownOff: true }, "")).toBe(true);
  expect(ownModelUnavailable({ ownOff: true }, "synthetic-provider")).toBe(false);
  expect(ownModelUnavailable({ ownOff: false }, "")).toBe(false);
  expect(ownModelUnavailable(undefined, "")).toBe(false);
  expect(
    ownModelUnavailable({ ownOff: true }, "", {
      elsewhere: create(ElsewhereSchema),
      removed: false,
    }),
  ).toBe(false);
  expect(ownModelUnavailable({ ownOff: true }, "", { elsewhere: undefined, removed: true })).toBe(
    false,
  );
});
