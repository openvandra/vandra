import { create, toBinary } from "@bufbuild/protobuf";
import { expect, test } from "vitest";
import { QueuedMessageSchema, QueueIndexSchema } from "./gen/vandra/app/v1/app_pb.ts";
import { decodeQueue } from "./queue.ts";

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

test("reads no queue before the index arrives", () => {
  expect(decodeQueue([entry(1n, "first")])).toEqual({ entries: [], starting: undefined });
});
