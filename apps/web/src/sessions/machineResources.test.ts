import { create } from "@bufbuild/protobuf";
import { MachineResourcesSchema } from "@vandra/app";
import { expect, test } from "vitest";
import { memoryLows, memoryStatus } from "./machineResources.ts";

test("unavailable readings differ from exhausted memory", () => {
  const r = create(MachineResourcesSchema, { totalBytes: 100n });
  expect(memoryStatus(r)).toBeUndefined();
  r.availableBytes = 0n;
  expect(memoryStatus(r)?.level).toBe("resources.critical");
  r.availableBytes = 5n;
  expect(memoryStatus(r)?.level).toBe("resources.warning");
  r.availableBytes = 15n;
  expect(memoryStatus(r)?.level).toBe("resources.normal");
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
  expect(memoryStatus(r)).toEqual({ level: "resources.critical", bytes: 4n });
  r.availableBytes = 30n;
  r.cgroupAvailableBytes = 12n;
  r.cgroupAvailableFraction = 0.12;
  expect(memoryStatus(r)).toEqual({ level: "resources.critical", bytes: 12n });
  r.availableBytes = 450n;
  r.cgroupAvailableFraction = 0.85;
  r.cgroupAvailableBytes = 85n;
  expect(memoryStatus(r)).toEqual({ level: "resources.normal", bytes: 85n });
  r.cgroupAvailableFraction = 0.12;
  r.cgroupAvailableBytes = 12n;
  r.availableBytes = undefined;
  expect(memoryStatus(r)).toEqual({ level: "resources.warning", bytes: 12n });
});

test("rapid swap growth is visible even when the host reports ample memory", () => {
  const r = create(MachineResourcesSchema, {
    totalBytes: 1000n,
    availableBytes: 300n,
    swapUsedBytes: 500n,
    rapidSwapGrowthBytes: 60n,
  });
  expect(memoryStatus(r)).toEqual({ level: "resources.rapidSwap", bytes: 60n });
  r.availableBytes = undefined;
  expect(memoryStatus(r)?.level).toBe("resources.rapidSwap");
  r.rapidSwapGrowthBytes = undefined;
  expect(memoryStatus(r)).toBeUndefined();
});
