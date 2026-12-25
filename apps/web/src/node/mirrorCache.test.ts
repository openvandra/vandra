import type { MirrorCopy } from "@openvandra/keywire/state";
import { afterEach, expect, it, vi } from "vitest";
import { heldMirror, keepMirror, loadMirror, loadMirrors, saveMirror } from "./mirrorCache.ts";
import { storage } from "./storageFixture.ts";

afterEach(() => vi.restoreAllMocks());

const copy = (collection: string, seq = 1n): MirrorCopy => ({
  node: new Uint8Array(32).fill(2),
  collection,
  epoch: new Uint8Array(16).fill(1),
  seq,
  rows: [{ id: "r", version: 1n, data: Uint8Array.of(1), deleted: false }],
});

it("holds a view's collection at once, before storage has it", async () => {
  storage();
  const kept = keepMirror("n", "turns/a", copy("turns/a", 5n));
  expect(heldMirror("n", "turns/a")).toMatchObject({ seq: 5n });
  await kept;
  expect(await loadMirror("n", "turns/a")).toMatchObject({ seq: 5n });
});

it("lets the least lately shown views' collections go, never a Node's own", async () => {
  storage();
  await saveMirror("n", "sessions", copy("sessions"));
  for (let i = 0; i <= 160; i++) await keepMirror("n", `turns/${i}`, copy(`turns/${i}`), i);
  const stored = await loadMirrors("n", ["sessions", "turns/0", "turns/1", "turns/160"]);
  expect([...stored.keys()]).toEqual(["sessions", "turns/1", "turns/160"]);
});
