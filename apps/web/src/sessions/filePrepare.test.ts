import { create, toBinary } from "@bufbuild/protobuf";
import type { Row } from "@openvandra/keywire/state";
import { PREPARES, PreparePhase, ShownPrepareSchema } from "@vandra/app";
import { expect, it } from "vitest";
import { type PrepareClient, prepare } from "./filePrepare.ts";

const blob = "image/s/shown/t/0";

// node mirrors PREPARES as a Node would: put writes the blob's row anew.
function node() {
  const rows = new Map<string, Row>();
  let version = 0n;
  let changed: (c: { upserted: Row[]; removed: string[] }) => void = () => {};
  const commands: string[] = [];
  const put = (phase: PreparePhase, hashed = 0n) => {
    const data = toBinary(
      ShownPrepareSchema,
      create(ShownPrepareSchema, { phase, hashed, size: 8n }),
    );
    const row = { id: blob, version: ++version, data, deleted: false };
    rows.set(blob, row);
    changed({ upserted: [row], removed: [] });
  };
  // drop lets the row go; told, as a tombstone is, or not, as a reset
  // that no longer holds it.
  const drop = (told: boolean) => {
    rows.delete(blob);
    if (told) changed({ upserted: [], removed: [blob] });
  };
  const client = {
    mirror(collection: string, onChange: typeof changed) {
      expect(collection).toBe(PREPARES);
      changed = onChange;
      return { synced: true, get: (id: string) => rows.get(id), close: async () => {} };
    },
    async command(name: string) {
      commands.push(name);
      return { accepted: true as const };
    },
  } as unknown as PrepareClient;
  return { client, put, drop, commands };
}

it("takes no row left from an earlier prepare as this one's end", async () => {
  const n = node();
  // A prepare the Node stopped during, before.
  n.put(PreparePhase.FAILED);
  const told: number[] = [];
  let done = false;
  const p = prepare(n.client, blob, (h) => told.push(h)).then((ended) => {
    done = true;
    return ended;
  });
  await Promise.resolve();
  await Promise.resolve();
  expect(n.commands).toEqual(["file.prepare"]);
  expect(done).toBe(false);
  n.put(PreparePhase.HASHING, 4n);
  n.put(PreparePhase.READY, 8n);
  expect(await p).toBe("ready");
  expect(told).toEqual([4]);
});

it("fails as gone for a file changed since it was shown", async () => {
  const n = node();
  const p = prepare(n.client, blob, () => {});
  await Promise.resolve();
  await Promise.resolve();
  n.put(PreparePhase.CHANGED);
  await expect(p).rejects.toMatchObject({ code: "gone" });
});

it("tells a prepare whose row was let go of before it was seen to end as lost", async () => {
  const n = node();
  const p = prepare(n.client, blob, () => {});
  await Promise.resolve();
  await Promise.resolve();
  // Hashed, then let go of, while the client heard nothing.
  n.drop(true);
  expect(await p).toBe("lost");
});

it("tells a prepare whose row a reconnection no longer holds as lost", async () => {
  const n = node();
  n.put(PreparePhase.FAILED);
  const p = prepare(n.client, blob, () => {}, undefined, 20);
  await Promise.resolve();
  await Promise.resolve();
  // The reset after reconnecting leaves no row, and says nothing of it.
  n.drop(false);
  expect(await p).toBe("lost");
});
