import type { Row } from "@bowl42/keywire/state";
import { create, toBinary } from "@bufbuild/protobuf";
import { PREPARES, PreparePhase, ShownPrepareSchema } from "@vandra/app";
import { expect, it } from "vitest";
import { type PrepareClient, prepare } from "./filePrepare.ts";

const blob = "image/s/shown/t/0";

// node mirrors PREPARES as a Node would: put writes the blob's row anew.
function node() {
  const rows = new Map<string, Row>();
  let version = 0n;
  let changed = () => {};
  const commands: string[] = [];
  const put = (phase: PreparePhase, hashed = 0n) => {
    const data = toBinary(
      ShownPrepareSchema,
      create(ShownPrepareSchema, { phase, hashed, size: 8n }),
    );
    rows.set(blob, { id: blob, version: ++version, data, deleted: false });
    changed();
  };
  const client = {
    mirror(collection: string, onChange: () => void) {
      expect(collection).toBe(PREPARES);
      changed = onChange;
      return { synced: true, get: (id: string) => rows.get(id), close: async () => {} };
    },
    async command(name: string) {
      commands.push(name);
      return { accepted: true as const };
    },
  } as unknown as PrepareClient;
  return { client, put, commands };
}

it("takes no row left from an earlier prepare as this one's end", async () => {
  const n = node();
  // A prepare the Node stopped during, before.
  n.put(PreparePhase.FAILED);
  const told: number[] = [];
  let done = false;
  const p = prepare(n.client, blob, (h) => told.push(h)).then(() => {
    done = true;
  });
  await Promise.resolve();
  await Promise.resolve();
  expect(n.commands).toEqual(["shown.prepare"]);
  expect(done).toBe(false);
  n.put(PreparePhase.HASHING, 4n);
  n.put(PreparePhase.READY, 8n);
  await p;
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
