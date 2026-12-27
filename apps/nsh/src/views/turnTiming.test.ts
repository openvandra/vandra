import { create } from "@bufbuild/protobuf";
import { TurnSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { turnGuests, turnRecordsForItems, turnTimings } from "./turnTiming.ts";

test("timing uses the latest non-rewound same-epoch range and durable offsets", () => {
  const epoch = new Uint8Array([1]);
  const records = [
    create(TurnSchema, {
      id: "first",
      epoch,
      start: 10n,
      end: 30n,
      startedMs: 1000n,
      endedMs: 4000n,
    }),
    create(TurnSchema, {
      id: "nested",
      epoch,
      start: 20n,
      end: 25n,
      startedMs: 2000n,
      endedMs: 3000n,
    }),
    create(TurnSchema, {
      id: "rewound",
      epoch,
      start: 23n,
      end: 30n,
      startedMs: 9n,
      rewound: true,
    }),
    create(TurnSchema, { id: "other", epoch: new Uint8Array([2]), start: 24n, startedMs: 8n }),
    create(TurnSchema, { id: "live", epoch, start: 30n, startedMs: 5000n }),
  ];
  const result = turnTimings(
    records,
    new Map([
      ["nested", 24n],
      ["first", 25n],
      ["live", 30n],
      ["before", 9n],
    ]),
    epoch,
  );
  expect(result.get("nested")).toEqual({ startedAt: 2000, endedAt: 3000 });
  expect(result.get("first")).toEqual({ startedAt: 1000, endedAt: 4000 });
  expect(result.get("live")).toEqual({ startedAt: 5000, endedAt: undefined });
  expect(result.has("before")).toBe(false);
});

test("guest attribution follows durable same-epoch turns even without timing", () => {
  const epoch = new Uint8Array([1]);
  const records = [
    create(TurnSchema, {
      id: "valid",
      epoch,
      start: 10n,
      end: 20n,
      guest: { name: "sam", anonymous: true },
    }),
    create(TurnSchema, {
      id: "rewound",
      epoch,
      start: 15n,
      end: 20n,
      rewound: true,
      guest: { name: "other" },
    }),
    create(TurnSchema, {
      id: "elsewhere",
      epoch: new Uint8Array([2]),
      start: 16n,
      guest: { name: "other" },
    }),
  ];
  const result = turnGuests(
    records,
    new Map([
      ["user", 16n],
      ["outside", 20n],
    ]),
    epoch,
  );
  expect(result.get("user")?.name).toBe("sam");
  expect(result.get("user")?.anonymous).toBe(true);
  expect(result.has("outside")).toBe(false);
});

test("turn origin follows only the matching durable, non-rewound record", () => {
  const epoch = new Uint8Array([1]);
  const records = [
    create(TurnSchema, {
      id: "current",
      epoch,
      start: 1n,
      end: 3n,
      via: { node: "linux-box", agent: "sample" },
    }),
    create(TurnSchema, {
      id: "rewound",
      epoch,
      start: 2n,
      end: 3n,
      rewound: true,
      via: { node: "other", agent: "sample" },
    }),
    create(TurnSchema, {
      id: "other-epoch",
      epoch: new Uint8Array([2]),
      start: 2n,
      via: { node: "other", agent: "sample" },
    }),
  ];
  const result = turnRecordsForItems(
    records,
    new Map([
      ["answer", 2n],
      ["outside", 3n],
    ]),
    epoch,
  );
  expect(result.get("answer")?.via?.node).toBe("linux-box");
  expect(result.has("outside")).toBe(false);
});
