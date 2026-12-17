import type { LogHandler, Mirror, Remote, Row, RowChanges } from "@bowl42/keywire/state";
import { expect, it } from "vitest";
import { maxWaiting, Streams, streamBudget } from "./streams.ts";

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
    log(_name: string, _h: LogHandler) {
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
  expect(s.open).toBe(1);
});

it("keeps streams within the budget, a subscription past it waiting for one to close", () => {
  const { client, open } = fakeClient();
  const s = new Streams(client);
  const fulls: boolean[] = [];
  s.watch((f) => fulls.push(f));
  const held = Array.from({ length: streamBudget }, (_, i) => s.mirror(`c${i}`));
  expect(s.full).toBe(false);
  const log = s.log("transcript", { entries: () => {} });
  const extra = s.mirror("extra");
  expect(open()).toBe(streamBudget);
  expect(s.full).toBe(true);
  expect(extra.synced).toBe(false);
  held[0]!.close();
  expect(open()).toBe(streamBudget);
  // The log, first to wait, has the stream; the mirror still waits.
  expect(s.full).toBe(true);
  // One given up while waiting takes no stream.
  extra.close();
  expect(s.full).toBe(false);
  expect(fulls).toEqual([true, false]);
  log.close();
  expect(open()).toBe(streamBudget - 1);
});

it("tells a mirror that fails to open so, holding no stream, at once or after waiting", () => {
  const { client, open, failing } = fakeClient();
  const s = new Streams(client);
  failing.add("bad");
  const now = s.mirror("bad");
  expect(now.error).toBeInstanceOf(Error);
  expect(s.open).toBe(0);
  // A later hold opens it afresh.
  failing.delete("bad");
  const again = s.mirror("bad");
  expect(again.error).toBeUndefined();
  expect(open()).toBe(1);
  // One that fails once a stream frees is told so; the close that freed
  // it does not throw, and the stream goes to the next waiting.
  const held = Array.from({ length: streamBudget - 1 }, (_, i) => s.mirror(`c${i}`));
  failing.add("late");
  const late = s.mirror("late");
  const next = s.mirror("next");
  expect(s.full).toBe(true);
  expect(() => held[0]!.close()).not.toThrow();
  expect(late.error).toBeInstanceOf(Error);
  expect(next.synced).toBe(true);
  expect(s.full).toBe(false);
  expect(s.open).toBe(streamBudget);
});

it("fails a subscription past those that may wait", () => {
  const { client } = fakeClient();
  const s = new Streams(client);
  for (let i = 0; i < streamBudget + maxWaiting; i++) s.mirror(`c${i}`);
  const over = s.mirror("over");
  expect(over.error).toBeInstanceOf(Error);
  over.close();
});
