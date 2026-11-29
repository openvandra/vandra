import { expect, test } from "vitest";
import { micHold } from "./micHold.ts";

// A fake clock and microphone: streams opened, and which are stopped.
function setup() {
  let t = 0;
  const timers: { at: number; f: () => void }[] = [];
  const opened: { input: string; stopped: boolean }[] = [];
  const hold = micHold({
    open: async (input) => {
      const o = { input, stopped: false };
      opened.push(o);
      const track = {
        get readyState() {
          return o.stopped ? "ended" : "live";
        },
        stop: () => {
          o.stopped = true;
        },
      };
      return { getAudioTracks: () => [track], getTracks: () => [track] } as unknown as MediaStream;
    },
    now: () => t,
    setTimer: (f, ms) => {
      const timer = { at: t + ms, f };
      timers.push(timer);
      return timer;
    },
    clearTimer: (x) => timers.splice(timers.indexOf(x as (typeof timers)[0]) >>> 0, 1),
  });
  const advance = async (ms: number) => {
    t += ms;
    for (const timer of timers.filter((x) => x.at <= t)) {
      timers.splice(timers.indexOf(timer), 1);
      timer.f();
    }
    await Promise.resolve();
    await Promise.resolve();
  };
  return { hold, opened, advance };
}

test("a take soon after another reuses the open microphone, which closes once left", async () => {
  const { hold, opened, advance } = setup();
  await hold.take("");
  hold.done(30_000);
  await advance(10_000);
  await hold.take("");
  expect(opened.length).toBe(1);
  // Never closed under a take, however long it runs.
  await advance(60_000);
  expect(opened[0]!.stopped).toBe(false);
  hold.done(30_000);
  await advance(30_000);
  expect(opened[0]!.stopped).toBe(true);
  await hold.take("");
  expect(opened.length).toBe(2);
});

test("warming opens ahead and closes if no take comes; a kept one stays", async () => {
  const { hold, opened, advance } = setup();
  hold.warm("", 5_000);
  await advance(0);
  expect(opened.length).toBe(1);
  await advance(5_000);
  expect(opened[0]!.stopped).toBe(true);

  const unkeep = hold.keep("a", 30_000);
  await advance(0);
  hold.warm("a", 1_000);
  await advance(3_600_000);
  expect(opened[1]!.stopped).toBe(false);
  unkeep();
  await advance(30_000);
  expect(opened[1]!.stopped).toBe(true);
});

test("another input chosen closes the one open", async () => {
  const { hold, opened } = setup();
  await hold.take("a");
  hold.done(30_000);
  await hold.take("b");
  expect(opened.map((o) => [o.input, o.stopped])).toEqual([
    ["a", true],
    ["b", false],
  ]);
});

test("says which input is open as it opens, lingers, closes and changes", async () => {
  const { hold, advance } = setup();
  const seen: (string | undefined)[] = [];
  hold.subscribe(() => seen.push(hold.open()));
  const taking = hold.take("a");
  expect(hold.open()).toBeUndefined();
  await taking;
  await advance(0);
  expect(hold.open()).toBe("a");
  hold.done(30_000);
  await advance(29_000);
  expect(hold.open()).toBe("a");
  await advance(1_000);
  expect(hold.open()).toBeUndefined();

  hold.warm("a", 5_000);
  await advance(0);
  await hold.take("b");
  await advance(0);
  expect(hold.open()).toBe("b");
  expect(seen).toEqual(["a", undefined, "a", undefined, "b"]);
});
