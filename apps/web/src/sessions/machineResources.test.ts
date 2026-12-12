import { create } from "@bufbuild/protobuf";
import { MachineResourcesSchema } from "@vandra/app";
import { expect, test } from "vitest";
import { headroom, memoryLows } from "./machineResources.ts";

test("unavailable readings differ from exhausted memory", () => {
  const r = create(MachineResourcesSchema, { totalBytes: 100n });
  expect(headroom(r)).toBeUndefined();
  r.availableBytes = 0n;
  expect(headroom(r)).toBe("resources.critical");
  r.availableBytes = 5n;
  expect(headroom(r)).toBe("resources.warning");
  r.availableBytes = 15n;
  expect(headroom(r)).toBe("resources.normal");
});

test("a short dip is visible in the hourly lows without filling gaps", () => {
  const r = create(MachineResourcesSchema, {
    sampledMs: 59n * 60000n + 10000n,
    history: [
      { minuteMs: 0n, availableBytes: 12n },
      { minuteMs: 60000n, availableBytes: 3n },
      { minuteMs: 59n * 60000n, availableBytes: 10n },
    ],
  });
  expect([...memoryLows(r)]).toEqual([
    [0, 3n],
    [3000000, 10n],
  ]);
});
