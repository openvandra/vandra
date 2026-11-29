import { create } from "@bufbuild/protobuf";
import { DeviceSchema } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { arrived, present } from "./arrivals.ts";

const device = (key: string, app = false) => create(DeviceSchema, { key, app, name: key });

describe("arrivals", () => {
  it("shows a joining machine once, not also its app", () => {
    const before = present([], [device("phone")]);
    const after = present(
      [{ key: "mac", name: "Studio" }],
      [device("phone"), device("mac-app", true)],
    );
    expect(arrived(new Set(before.map((a) => a.key)), after)).toEqual([
      { key: "mac", name: "Studio", machine: true },
    ]);
  });

  it("does not count what was there before the step opened", () => {
    expect(
      arrived(undefined, present([{ key: "mac", name: "Studio" }], [device("phone")])),
    ).toEqual([]);
  });
});
