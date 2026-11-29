import { create } from "@bufbuild/protobuf";
import { PricesSchema } from "@vandra/app";
import { expect, it } from "vitest";
import { pricesLine } from "./PriceSource.tsx";

it("says where the prices came from, while they are read, and why a read failed", () => {
  const now = Date.UTC(2026, 10, 12, 12);
  const row = (p: Parameters<typeof create<typeof PricesSchema>>[1]) => create(PricesSchema, p);
  expect(pricesLine(undefined, now)).toBe("");
  expect(
    pricesLine(
      row({ source: "models.dev", readMs: BigInt(now - 2 * 3600_000), models: 1234n }),
      now,
    ),
  ).toBe("Prices built in, then from models.dev, read 2 hours ago, for 1,234 models.");
  expect(pricesLine(row({ source: "models.dev", models: 60n }), now)).toBe(
    "Reading prices from models.dev…",
  );
  expect(pricesLine(row({ source: "models.dev", models: 60n, error: "timeout" }), now)).toBe(
    "Could not read prices from models.dev: timeout. The prices before stay in use.",
  );
  expect(pricesLine(row({ source: "catalog", models: 60n }), now)).toBe(
    "Prices built into the Node, for 60 models.",
  );
});
