import { create, toBinary } from "@bufbuild/protobuf";
import { Failure, type Remote } from "@openvandra/keywire/state";
import { ExitOfferCodeSchema, ExitStatusesSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { answering } from "../fixture-remote.ts";
import { ExitClient } from "./exits.ts";

test("Exit pages bound mirrors and discard a previous Node's status", async () => {
  let answer!: (data: Uint8Array) => void;
  let active = 0;
  let peak = 0;
  const client = new ExitClient();
  client.attach({
    mirror: () => {
      active++;
      peak = Math.max(peak, active);
      return {
        close: () => {
          active--;
        },
        rows: () => [],
      };
    },
    ...answering(
      () =>
        new Promise<Uint8Array>((resolve) => {
          answer = resolve;
        }),
    ),
  } as unknown as Remote);
  client.select("exits");
  client.attach(undefined);
  answer(toBinary(ExitStatusesSchema, create(ExitStatusesSchema, { exits: [{ id: "old" }] })));
  await Promise.resolve();
  await Promise.resolve();
  expect(client.snapshot.statuses).toEqual([]);
  expect(active).toBe(0);
  expect(peak).toBe(1);
});

test("lost offer responses are distinct from explicit refusal and never retried", async () => {
  let calls = 0;
  const client = new ExitClient();
  client.attach({
    ...answering(async () => {
      calls++;
      throw new Error("closed");
    }),
  } as unknown as Remote);
  await expect(client.offer([], 1n, "Synthetic")).rejects.toThrow(
    "did not confirm whether the invitation was created",
  );
  expect(calls).toBe(1);
  expect(client.snapshot.grants).toEqual([]);
  client.attach({
    ...answering(async () => {
      throw new Failure("denied", "Synthetic refusal");
    }),
  } as unknown as Remote);
  await expect(client.offer([], 1n, "Synthetic")).rejects.toThrow("Synthetic refusal");
  client.attach(undefined);
});

test("Exit mutations cannot overlap and late offer replies never cross Nodes", async () => {
  let answer!: (data: Uint8Array) => void;
  const client = new ExitClient();
  client.attach({
    ...answering(
      () =>
        new Promise<Uint8Array>((resolve) => {
          answer = resolve;
        }),
    ),
  } as unknown as Remote);
  const first = client.offer([], 1n, "Synthetic");
  await expect(client.offer([], 1n, "Second")).rejects.toThrow("Wait for the current Exit request");
  client.attach(undefined);
  answer(toBinary(ExitOfferCodeSchema, create(ExitOfferCodeSchema, { code: "synthetic-offer" })));
  await expect(first).rejects.toThrow("did not confirm");
  expect(client.snapshot.pending).toBe(false);
});
