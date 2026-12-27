import { expect, test } from "nsh/test";
import { frameSnapshot } from "./frame-snapshot.ts";

test("a frame publishes the newest Node state and closing cancels queued paint", () => {
  const queued = new Map<number, () => void>();
  let id = 0;
  const shown: string[] = [];
  const frame = frameSnapshot<string>(
    (value) => shown.push(value),
    (fn) => {
      queued.set(++id, fn);
      return id;
    },
    (key) => {
      queued.delete(key);
    },
  );
  frame.update("running");
  frame.update("recorded stop");
  expect(queued.size).toBe(1);
  expect(shown).toEqual([]);
  queued.get(1)!();
  queued.delete(1);
  expect(shown).toEqual(["recorded stop"]);
  frame.update("disconnected");
  const stale = queued.get(2)!;
  frame.close();
  stale();
  frame.update("late reply");
  expect(queued.size).toBe(0);
  expect(shown).toEqual(["recorded stop"]);
});
