import { create } from "@bufbuild/protobuf";
import { MachineResourcesSchema } from "@vandra/app";
import { expect, test } from "vitest";
import { headroom, memoryLows } from "./machineResources.ts";

test("unavailable readings differ from exhausted memory", () => {
  const r = create(MachineResourcesSchema, { totalBytes: 100n });
  expect(headroom(r)).toBeUndefined();
  r.availableBytes = 0n;
  expect(headroom(r)?.level).toBe("resources.critical");
  r.availableBytes = 5n;
  expect(headroom(r)?.level).toBe("resources.warning");
  r.availableBytes = 15n;
  expect(headroom(r)?.level).toBe("resources.normal");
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

test("host pressure and the available byte count can have different limits", () => {
  const r = create(MachineResourcesSchema, {
    totalBytes: 1000n,
    availableBytes: 450n,
    cgroupLimitBytes: 100n,
    cgroupAvailableBytes: 4n,
    cgroupAvailableFraction: 0.04,
  });
  expect(headroom(r)).toEqual({ level: "resources.critical", available: 4n });
  r.availableBytes = 30n;
  r.cgroupAvailableBytes = 12n;
  r.cgroupAvailableFraction = 0.12;
  expect(headroom(r)).toEqual({ level: "resources.critical", available: 12n });
  r.availableBytes = 450n;
  r.cgroupAvailableFraction = 0.85;
  r.cgroupAvailableBytes = 85n;
  expect(headroom(r)).toEqual({ level: "resources.normal", available: 85n });
  r.cgroupAvailableFraction = 0.12;
  r.cgroupAvailableBytes = 12n;
  r.availableBytes = undefined;
  expect(headroom(r)).toEqual({ level: "resources.warning", available: 12n });
});
