import { create } from "@bufbuild/protobuf";
import { DeviceSchema } from "@vandra/app";
import { expect, test } from "vitest";
import {
  countdown,
  handedOffBy,
  lapsing,
  ownTemporary,
  pairedForGood,
  timeLeft,
} from "./temporary.ts";

const now = 1_800_000_000_000;
const hour = 3_600_000;

test("words the time left in hours, then minutes", () => {
  expect(timeLeft(BigInt(now + 24 * hour), now)).toBe("24 h");
  expect(timeLeft(BigInt(now + 23 * hour + 59 * 60_000), now)).toBe("23 h");
  expect(timeLeft(BigInt(now + hour - 1), now)).toBe("60 min");
  expect(timeLeft(BigInt(now + 1), now)).toBe("1 min");
  expect(timeLeft(BigInt(now - hour), now)).toBe("1 min");
  expect(countdown(BigInt(now + 298_200), now)).toBe("4:59");
  expect(countdown(BigInt(now - 1), now)).toBe("0:00");
});

test("finds this device only while the Node lists it as temporary and live", () => {
  const own = "a".repeat(64);
  const device = (temporary: boolean, expiresMs: number, key = own) =>
    create(DeviceSchema, { key, temporary, expiresMs: BigInt(expiresMs) });
  expect(ownTemporary([device(true, now + hour)], own, now)?.key).toBe(own);
  expect(ownTemporary([device(false, now + hour)], own, now)).toBeUndefined();
  expect(ownTemporary([device(true, now)], own, now)).toBeUndefined();
  expect(ownTemporary([device(true, now + hour, "b".repeat(64))], own, now)).toBeUndefined();
  // Paired for good only once its row says so, not while rows load.
  expect(pairedForGood([device(false, 0)], own)).toBe(true);
  expect(pairedForGood([device(true, now + hour)], own)).toBe(false);
  expect(pairedForGood([], own)).toBe(false);
});

test("names the device that used a handoff only by its id", () => {
  const phone = create(DeviceSchema, { key: "p", handoff: "h1" });
  const other = create(DeviceSchema, { key: "o" });
  expect(handedOffBy([other, phone], "h1")).toBe(phone);
  expect(handedOffBy([other, phone], "h2")).toBeUndefined();
  expect(handedOffBy([other], undefined)).toBeUndefined();
});

test("says when a paired device lapses only once it has stayed away long", () => {
  const day = 24 * hour;
  const paired = (inDays: number, temporary = false) =>
    create(DeviceSchema, { expiresMs: BigInt(now + inDays * day), temporary });
  expect(lapsing(paired(29), now)).toBe(false);
  expect(lapsing(paired(6), now)).toBe(true);
  expect(lapsing(paired(0.5, true), now)).toBe(false);
  expect(lapsing(create(DeviceSchema, {}), now)).toBe(false);
});
