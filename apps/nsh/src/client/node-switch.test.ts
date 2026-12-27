import { memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { expect, test } from "nsh/test";
import { NativeClient } from "./client.ts";
import { nodeSwitch } from "./node-switch.ts";
import { PressedNotice } from "./notices.ts";

const turn = () => new Promise((resolve) => setTimeout(resolve, 0));

// The reader's ways to conversations on other Nodes, over a client that refuses
// to be sent elsewhere while it goes to one, as the real one does.
function reader(comingBack: () => Promise<void> | undefined = () => undefined) {
  const reached: string[] = [];
  const opened: string[] = [];
  const failed: string[] = [];
  const pressed = new PressedNotice();
  let arrive: ((error?: Error) => void) | undefined;
  const go = nodeSwitch(async (node) => {
    if (arrive) throw new Error("The Node selection is changing. Try again.");
    try {
      await new Promise<void>((resolve, reject) => {
        arrive = (error) => (error ? reject(error) : resolve());
      });
      reached.push(node);
    } finally {
      arrive = undefined;
    }
  }, comingBack);
  return {
    reached,
    opened,
    failed,
    moved: () => pressed.moved(),
    open: async (node: string, session: string) => {
      const wanted = pressed.moved();
      try {
        await go(node, wanted);
        if (!wanted()) return;
        // Opening it is a move of the reader's too, and must not undo itself.
        pressed.moved();
        opened.push(session);
      } catch (cause) {
        failed.push(String(cause));
      }
    },
    arrive: async (error?: Error) => {
      arrive?.(error);
      await turn();
    },
  };
}

test("a conversation on another Node opens, unless the reader went elsewhere on the way", async () => {
  const one = reader();
  const first = one.open("b", "first");
  await one.arrive();
  await first;
  expect(one.opened).toEqual(["first"]);
  const second = one.open("c", "second");
  one.moved();
  await one.arrive();
  await second;
  expect(one.opened).toEqual(["first"]);
});

test("of several asked for on the way only the last one opens, pressed twice or not", async () => {
  const one = reader();
  const ways = [one.open("b", "first"), one.open("b", "first")];
  await one.arrive();
  await one.arrive();
  await Promise.all(ways);
  expect(one.opened).toEqual(["first"]);
  const more = [one.open("c", "second"), one.open("d", "third"), one.open("e", "fourth")];
  await one.arrive();
  await one.arrive();
  await Promise.all(more);
  expect(one.reached).toEqual(["b", "b", "c", "e"]);
  expect(one.opened).toEqual(["first", "fourth"]);
  expect(one.failed).toEqual([]);
});

test("a Node that cannot be reached does not keep the next one waiting", async () => {
  const one = reader();
  const ways = [one.open("b", "first"), one.open("c", "second")];
  await one.arrive(new Error("gone"));
  await one.arrive();
  await Promise.all(ways);
  expect(one.failed).toEqual(["Error: gone"]);
  expect(one.opened).toEqual(["second"]);
});

test("a client that is coming back is waited for, but not without end", async () => {
  let over = () => {};
  let back: Promise<void> | undefined = new Promise((resolve) => {
    over = () => {
      back = undefined;
      resolve();
    };
  });
  const one = reader(() => back);
  const ways = [one.open("b", "first"), one.open("c", "second")];
  await one.arrive();
  expect(one.reached).toEqual([]);
  over();
  await turn();
  await one.arrive();
  await Promise.all(ways);
  expect(one.reached).toEqual(["c"]);
  expect(one.opened).toEqual(["second"]);

  // The real client: a store that never answers, one that fails, and a close.
  const held = memoryDeviceStore();
  let fail: (error: Error) => void = () => {};
  const client = new NativeClient({
    ...held,
    load: () =>
      new Promise((_resolve, reject) => {
        fail = reject;
      }),
  });
  expect(client.resumed()).toBe(undefined);
  client.snapshot = { ...client.snapshot, phase: "paired" };
  const resuming = client.resume();
  const began = Date.now();
  await client.resumed(60);
  expect(Date.now() - began >= 50).toBe(true);
  const waited = client.resumed();
  expect(waited === undefined).toBe(false);
  await turn();
  fail(new Error("locked"));
  await waited;
  await resuming;
  expect(client.resumed()).toBe(undefined);
  void client.resume();
  const closing = client.resumed(60);
  await client.close();
  await closing;
});
