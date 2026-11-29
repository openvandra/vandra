import { afterEach, expect, test, vi } from "vitest";
import { type Answer, latestSearch } from "./latestSearch.ts";

afterEach(() => {
  vi.useRealTimers();
});

test("asks once typing pauses and shows only the answer to the last text", async () => {
  vi.useFakeTimers();
  const pending = new Map<string, (out: string) => void>();
  const ask = vi.fn((text: string) => new Promise<string>((resolve) => pending.set(text, resolve)));
  const shown: Answer<string>[] = [];
  const s = latestSearch(ask, (a) => shown.push(a), 200);

  s.search("de");
  s.search("dep");
  await vi.advanceTimersByTimeAsync(200);
  expect(ask.mock.calls).toEqual([["dep"]]);

  // An answer that comes back after the text changed is dropped.
  s.search("deploy");
  await vi.advanceTimersByTimeAsync(200);
  pending.get("deploy")!("new");
  pending.get("dep")!("old");
  await vi.runAllTimersAsync();
  expect(shown).toEqual([{ text: "deploy", out: "new" }]);

  // Cleared, nothing is asked and what was asked is dropped.
  s.search("deployed");
  await vi.advanceTimersByTimeAsync(200);
  s.search("  ");
  await vi.advanceTimersByTimeAsync(200);
  pending.get("deployed")!("late");
  await vi.runAllTimersAsync();
  expect(ask).toHaveBeenCalledTimes(3);
  expect(shown).toHaveLength(1);
});
