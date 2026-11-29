import { afterEach, expect, it, vi } from "vitest";
import { heldLog, holdLog, loadLog, saveLog, trimmed } from "./logCache.ts";
import { storage } from "./storageFixture.ts";

afterEach(() => vi.restoreAllMocks());

const epoch = Uint8Array.of(1);
const entries = (n: number, size = 1) => Array.from({ length: n }, () => new Uint8Array(size));

it("keeps a log's latest entries, within a count and a size", () => {
  expect(
    trimmed({ node: Uint8Array.of(2), collection: "log", entries: entries(500), base: 10n, epoch }),
  ).toMatchObject({ base: 110n });
  expect(
    trimmed({ node: Uint8Array.of(2), collection: "log", entries: entries(500), base: 10n, epoch })
      .entries,
  ).toHaveLength(400);
  const big = trimmed({
    node: Uint8Array.of(2),
    collection: "log",
    entries: entries(3, 3 << 20),
    base: 0n,
    epoch,
  });
  expect(big).toMatchObject({ base: 2n });
  expect(big.entries).toHaveLength(1);
});

it("lets the least lately read logs go", async () => {
  storage();
  for (let i = 0; i < 31; i++)
    await saveLog(
      `n/${i}`,
      { node: Uint8Array.of(2), collection: "log", entries: entries(1), base: 0n, epoch },
      i,
    );
  expect(await loadLog("n/0")).toBeUndefined();
  expect(await loadLog("n/1")).toMatchObject({ base: 0n });
  // Read again, it is the latest.
  await saveLog(
    "n/1",
    { node: Uint8Array.of(2), collection: "log", entries: entries(2), base: 5n, epoch },
    99,
  );
  await saveLog(
    "n/31",
    { node: Uint8Array.of(2), collection: "log", entries: entries(1), base: 0n, epoch },
    100,
  );
  expect(await loadLog("n/1")).toMatchObject({ base: 5n });
  expect(await loadLog("n/2")).toBeUndefined();
});

it("shows a log this page held without reading storage", async () => {
  // No storage fixture: storage cannot be read.
  holdLog("n/held", {
    node: Uint8Array.of(2),
    collection: "log",
    entries: entries(2),
    base: 3n,
    epoch,
  });
  expect(await loadLog("n/held")).toMatchObject({ base: 3n });
  expect(heldLog("n/held")?.entries).toHaveLength(2);
});
