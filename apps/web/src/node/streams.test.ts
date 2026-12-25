import type { LogHandler, Mirror, Remote, Row, RowChanges } from "@openvandra/keywire/state";
import { expect, it } from "vitest";
import { Streams } from "./streams.ts";

// fakeClient opens a fake stream per mirror or log, counting those open.
function fakeClient() {
  const mirrors: {
    collection: string;
    tell: (c: RowChanges) => void;
    rows: Row[];
    closed: boolean;
  }[] = [];
  let logs = 0;
  const open = () => mirrors.filter((m) => !m.closed).length + logs;
  const failing = new Set<string>();
  const client: Pick<Remote, "mirror" | "log"> = {
    mirror(collection, onChange) {
      if (failing.has(collection)) throw new Error(`no ${collection}`);
      const m = { collection, tell: onChange ?? (() => {}), rows: [] as Row[], closed: false };
      mirrors.push(m);
      return {
        collection,
        get synced() {
          return true;
        },
        rows: () => m.rows[Symbol.iterator](),
        get: (id: string) => m.rows.find((r) => r.id === id),
        close: () => {
          m.closed = true;
        },
      } as unknown as Mirror;
    },
    log(name: string, _h: LogHandler) {
      if (failing.has(name)) throw new Error(`no ${name}`);
      logs++;
      return {
        close: () => {
          logs--;
        },
      } as unknown as ReturnType<Remote["log"]>;
    },
  };
  return { client, mirrors, open, failing };
}

const row = (id: string) => ({ id, data: new Uint8Array([1]) }) as unknown as Row;

it("shares one stream among the holds on a collection, closed with the last", async () => {
  const { client, mirrors, open } = fakeClient();
  const s = new Streams(client);
  const heard: string[] = [];
  const one = s.mirror("sessions", () => heard.push("one"));
  const two = s.mirror("sessions", () => heard.push("two"));
  expect(open()).toBe(1);
  mirrors[0]!.rows.push(row("a"));
  mirrors[0]!.tell({ upserted: [row("a")], removed: [] });
  await Promise.resolve();
  expect(heard).toContain("one");
  expect(heard).toContain("two");
  expect([...two.rows()].map((r) => r.id)).toEqual(["a"]);
  // A hold taken later is told what is there.
  const later: RowChanges[] = [];
  s.mirror("sessions", (c) => later.push(c));
  await Promise.resolve();
  expect(later[0]?.upserted.map((r) => r.id)).toEqual(["a"]);
  one.close();
  two.close();
  expect(open()).toBe(1);
});

it("tells a mirror that fails to open so, and opens it afresh for a later hold", () => {
  const { client, open, failing } = fakeClient();
  const s = new Streams(client);
  failing.add("bad");
  const now = s.mirror("bad");
  expect(now.error).toBeInstanceOf(Error);
  expect(open()).toBe(0);
  // A later hold opens it afresh.
  failing.delete("bad");
  const again = s.mirror("bad");
  expect(again.error).toBeUndefined();
  expect(open()).toBe(1);
});

it("follows nothing for a log that fails to start, rather than throwing", () => {
  const { client, open, failing } = fakeClient();
  const s = new Streams(client);
  failing.add("transcript");
  const log = s.log("transcript", { entries: () => {} });
  expect(open()).toBe(0);
  expect(() => log.close()).not.toThrow();
});
