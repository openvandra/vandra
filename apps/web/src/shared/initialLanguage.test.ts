import { afterEach, expect, it, vi } from "vitest";
import { waitForInitialLanguage } from "./initialLanguage.ts";

afterEach(() => vi.useRealTimers());

it("lets a ready catalog render immediately and releases the deadline", async () => {
  vi.useFakeTimers();
  await waitForInitialLanguage(Promise.resolve());
  expect(vi.getTimerCount()).toBe(0);
});

it("releases startup at the deadline while letting a late catalog apply", async () => {
  vi.useFakeTimers();
  let complete!: () => void;
  let language = "en";
  const loading = new Promise<void>((resolve) => {
    complete = resolve;
  }).then(() => {
    language = "ja";
  });
  let ready = false;
  const startup = waitForInitialLanguage(loading).then(() => {
    ready = true;
  });
  await vi.advanceTimersByTimeAsync(2999);
  expect(ready).toBe(false);
  await vi.advanceTimersByTimeAsync(1);
  await startup;
  expect(language).toBe("en");
  complete();
  await loading;
  expect(language).toBe("ja");
  expect(vi.getTimerCount()).toBe(0);
});
