import { create } from "@bufbuild/protobuf";
import { DeviceSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { deviceExpiry } from "./deviceExpiry.ts";

test("expiry is shown only when supplied, and ordinary devices warn near lapse", () => {
  const now = 1_000_000;
  expect(deviceExpiry(create(DeviceSchema, { temporary: true }), now)).toBe(undefined);
  expect(
    deviceExpiry(create(DeviceSchema, { temporary: true, expiresMs: BigInt(now + 61000) }), now),
  ).toEqual({ kind: "temporary", minutes: 2 });
  expect(
    deviceExpiry(
      create(DeviceSchema, { temporary: true, expiresMs: BigInt(now + 3_599_999) }),
      now,
    ),
  ).toEqual({ kind: "temporary", minutes: 60 });
  expect(
    deviceExpiry(
      create(DeviceSchema, { temporary: true, expiresMs: BigInt(now + 3_600_000) }),
      now,
    ),
  ).toEqual({ kind: "temporary", minutes: 60, hours: 1 });
  expect(deviceExpiry(create(DeviceSchema, { expiresMs: BigInt(now + 8 * 86400000) }), now)).toBe(
    undefined,
  );
  expect(deviceExpiry(create(DeviceSchema, { expiresMs: BigInt(now + 86400000) }), now)).toEqual({
    kind: "expires",
    at: now + 86400000,
  });
});
