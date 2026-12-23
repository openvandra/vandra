import { create, toBinary } from "@bufbuild/protobuf";
import { expect, test } from "vitest";
import {
  QueuedMessageSchema,
  QueueIndexSchema,
  SentMessage_State,
} from "./gen/vandra/app/v1/app_pb.ts";
import { decodeQueue, emptyQueue } from "./queue.ts";

const entry = (id: bigint, text: string) => ({
  id: id.toString(16).padStart(16, "0"),
  data: toBinary(QueuedMessageSchema, create(QueuedMessageSchema, { id, text })),
});
const index = (order: bigint[], starting?: string) => ({
  id: "index",
  data: toBinary(
    QueueIndexSchema,
    create(QueueIndexSchema, {
      order,
      ...(starting ? { starting: { id: 9n, text: starting } } : {}),
    }),
  ),
});

test("orders entries by the index and skips ones not arrived yet", () => {
  const q = decodeQueue([entry(2n, "second"), entry(3n, "third"), index([3n, 8n, 2n], "first")]);
  expect(q.entries.map((e) => e.text)).toEqual(["third", "second"]);
  expect(q.starting?.text).toBe("first");
});

test("says the queue waits for earlier work", () => {
  const waiting = {
    id: "index",
    data: toBinary(
      QueueIndexSchema,
      create(QueueIndexSchema, { order: [1n], waitingForEarlierWork: true }),
    ),
  };
  expect(decodeQueue([entry(1n, "held"), waiting]).waitingForEarlierWork).toBe(true);
  expect(decodeQueue([entry(1n, "first"), index([1n])]).waitingForEarlierWork).toBe(false);
});

test("reads no queue before the index arrives", () => {
  expect(decodeQueue([entry(1n, "first")])).toEqual(emptyQueue);
});

test("reads durable sent outcomes after all queue entries have gone", () => {
  const q = decodeQueue([
    {
      id: "index",
      data: toBinary(
        QueueIndexSchema,
        create(QueueIndexSchema, {
          sent: [
            { sentId: "removed", state: SentMessage_State.REMOVED },
            { sentId: "steered", state: SentMessage_State.STEERED, turn: "1" },
          ],
        }),
      ),
    },
  ]);
  expect(q.entries).toEqual([]);
  expect(q.sent).toMatchObject([
    { sentId: "removed", state: SentMessage_State.REMOVED },
    { sentId: "steered", state: SentMessage_State.STEERED, turn: "1" },
  ]);
});

test("a pending start only waits for memory when the Node reports a hold", () => {
  const starting = { id: 1n, text: "held" };
  const data = toBinary(
    QueueIndexSchema,
    create(QueueIndexSchema, { starting, waitingForMemory: true }),
  );
  const q = decodeQueue([{ id: "index", data }]);
  expect(q.starting?.text).toBe("held");
  expect(q.waitingForMemory).toBe(true);
  expect(decodeQueue([index([], "ready")]).waitingForMemory).toBe(false);
});
