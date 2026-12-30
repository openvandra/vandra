import { create } from "@bufbuild/protobuf";
import { UpdateSchema, UpdateState } from "@vandra/app";
import { expect, test } from "nsh/test";
import { updateOffered } from "./UpdatesPage.tsx";

test("only an installable, idle release is offered", () => {
  expect(updateOffered(undefined)).toBe(false);
  expect(updateOffered(create(UpdateSchema, { available: "1.1.0" }))).toBe(true);
  expect(updateOffered(create(UpdateSchema, { available: "1.1.0", unsupported: "manual" }))).toBe(
    false,
  );
  for (const state of [UpdateState.CHECKING, UpdateState.DOWNLOADING, UpdateState.READY]) {
    expect(updateOffered(create(UpdateSchema, { available: "1.1.0", state }))).toBe(false);
  }
});
