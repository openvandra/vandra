import { create, toBinary } from "@bufbuild/protobuf";
import type { Row } from "@openvandra/keywire/state";
import { ModelCallSchema, ModelCallsSchema } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { cacheShare, callsOf } from "./modelCalls.ts";

const call = (n: bigint, input: bigint, cacheRead: bigint, priced = true): Row => ({
  id: n.toString(16).padStart(16, "0"),
  version: n,
  deleted: false,
  data: toBinary(
    ModelCallSchema,
    create(ModelCallSchema, { n, usage: { input, cacheRead, model: "m", priced, cost: 0.5 } }),
  ),
});

describe("callsOf", () => {
  it("orders the requests, and says how each context changed from the one just before", () => {
    const sum: Row = {
      id: "sum",
      version: 9n,
      deleted: false,
      data: toBinary(
        ModelCallsSchema,
        create(ModelCallsSchema, { usage: { requests: 9n, input: 30n, cacheRead: 90n } }),
      ),
    };
    // Request 6 was dropped: 7 has no request just before it to compare.
    const { sum: got, calls } = callsOf([
      call(8n, 10n, 40n, false),
      sum,
      call(5n, 10n, 10n),
      call(7n, 10n, 30n),
    ]);
    expect(calls.map((c) => [c.n, c.context, c.change])).toEqual([
      [5, 20, undefined],
      [7, 40, undefined],
      [8, 50, 10],
    ]);
    expect(calls.map((c) => c.cost)).toEqual([0.5, 0.5, undefined]);
    expect(got?.usage?.requests).toBe(9n);
    expect(cacheShare(got)).toBe(0.75);
  });
});
