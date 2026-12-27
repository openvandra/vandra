import { create, toBinary } from "@bufbuild/protobuf";
import { Failure, type LogHandler, type Remote } from "@openvandra/keywire/state";
import { type Item, LiveEntrySchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { followLive } from "./live.ts";

test("live text appends by UTF-8 offset and resets without retaining a previous turn", async () => {
  let handler!: LogHandler;
  let shown: Item[] = [];
  let syncing = false;
  let closed = false;
  const remote = {
    log: (_name: string, next: LogHandler) => {
      handler = next;
      return {
        close: () => {
          closed = true;
        },
      };
    },
    readLog: async () => ({}),
  } as unknown as Remote;
  const stop = followLive(
    remote,
    "synthetic",
    (items) => {
      shown = items;
    },
    (error) => {
      throw error;
    },
    (pending) => {
      syncing = pending;
    },
  );
  try {
    handler.reset?.(0n, new Uint8Array(16));
    expect(syncing).toBe(true);
    handler.entries(
      0n,
      [
        toBinary(
          LiveEntrySchema,
          create(LiveEntrySchema, {
            change: {
              case: "whole",
              value: { id: "reply", kind: { case: "agent", value: { text: "Hi " } } },
            },
          }),
        ),
      ],
      false,
    );
    expect(shown[0].kind.case === "agent" && shown[0].kind.value.text).toBe("Hi ");
    expect(syncing).toBe(true);
    handler.entries(
      1n,
      [
        toBinary(
          LiveEntrySchema,
          create(LiveEntrySchema, {
            change: { case: "append", value: { id: "reply", from: 3n, text: "🌱" } },
          }),
        ),
      ],
      true,
    );
    expect(shown[0].kind.case === "agent" && shown[0].kind.value.text).toBe("Hi 🌱");
    expect(syncing).toBe(false);
    handler.reset?.(0n, new Uint8Array(16));
    expect(syncing).toBe(true);
    handler.entries(0n, [], true);
    expect(shown).toEqual([]);
  } finally {
    stop();
  }
  expect(closed).toBe(true);
});

test("a denied live log reports the refusal, clears stale items and stops retrying", async () => {
  let error: Error | undefined;
  let attempts = 0;
  const remote = {
    log() {
      attempts++;
      return {
        get error() {
          return error;
        },
        close() {},
      };
    },
  } as unknown as Remote;
  let shown: Item[] | undefined;
  const failures: unknown[] = [];
  const stop = followLive(
    remote,
    "synthetic",
    (items) => {
      shown = items;
    },
    (cause) => failures.push(cause),
  );
  try {
    error = new Failure("forbidden", "Access denied");
    await new Promise((resolve) => setTimeout(resolve, 1750));
    expect(attempts).toBe(1);
    expect(failures).toEqual([error]);
    expect(shown).toEqual([]);
  } finally {
    stop();
  }
});

test("an oversized live stream is let go of and read again from its start, not once closed", async () => {
  const handlers: LogHandler[] = [];
  let closed = 0;
  let shown: Item[] | undefined;
  let syncing = false;
  const remote = {
    log: (_: string, next: LogHandler) => {
      handlers.push(next);
      return { close: () => closed++ };
    },
  } as unknown as Remote;
  const whole = (id: string) =>
    toBinary(
      LiveEntrySchema,
      create(LiveEntrySchema, {
        change: { case: "whole", value: { id, kind: { case: "agent", value: { text: id } } } },
      }),
    );
  const stop = followLive(
    remote,
    "synthetic",
    (items) => {
      shown = items;
    },
    (error) => {
      throw error;
    },
    (pending) => {
      syncing = pending;
    },
  );
  try {
    handlers[0].entries(0n, [whole("before")], false);
    expect(shown?.length).toBe(1);
    handlers[0].entries(1n, [new Uint8Array(8 * 1024 * 1024 + 1)], false);
    expect(closed).toBe(1);
    expect(shown).toEqual([]);
    expect(syncing).toBe(false);
    handlers[0].entries(2n, [whole("late")], true);
    expect(shown).toEqual([]);
    expect(handlers.length).toBe(1);
    await new Promise((resolve) => setTimeout(resolve, 700));
    expect(handlers.length).toBe(2);
    handlers[1].entries(0n, [whole("again")], true);
    expect(shown?.map((item) => item.id)).toEqual(["again"]);
  } finally {
    stop();
  }
  expect(closed).toBe(2);
  handlers[1].entries(1n, [whole("late")], true);
  expect(shown?.map((item) => item.id)).toEqual(["again"]);
});
