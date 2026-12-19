import { expect, it, vi } from "vitest";
import { mirroredRows } from "./mirroredRows.ts";

const row = (id: string, value: number, version = 1n) => ({
  id,
  data: Uint8Array.of(value),
  version,
  deleted: false,
});

it("decodes only changed rows and keeps previous snapshots intact", () => {
  const decode = vi.fn((bytes: Uint8Array) => bytes[0]);
  const publish = vi.fn();
  const apply = mirroredRows(decode, publish);
  apply({ upserted: [row("a", 1), row("b", 2)], removed: [] });
  apply({ upserted: [], removed: [] });
  apply({ upserted: [row("a", 3, 2n)], removed: [] });
  expect(decode).toHaveBeenCalledTimes(3);
  expect(publish.mock.calls).toEqual([[[1, 2]], [[3, 2]]]);
});

it("takes authoritative replacements after an epoch reset and forgets removed rows", () => {
  const publish = vi.fn();
  const apply = mirroredRows((bytes) => bytes[0], publish);
  apply({ upserted: [row("a", 1, 9n), row("b", 2)], removed: [] });
  apply({ upserted: [row("a", 4)], removed: ["b"] });
  expect(publish).toHaveBeenLastCalledWith([4]);
  apply({ upserted: [], removed: ["a"] });
  expect(publish).toHaveBeenLastCalledWith([]);
});
