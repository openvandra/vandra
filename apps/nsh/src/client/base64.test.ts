import { expect, test } from "nsh/test";
import { decodeFrame, encodeFile } from "./base64.ts";
import { LiveText } from "./live-text.ts";

test("file slices preserve all byte values, padding and ordering and stop on disposal", async () => {
  const data = Uint8Array.from({ length: 30001 }, (_, i) => i % 256);
  expect(
    atob((await encodeFile(data))!) === Array.from(data, (b) => String.fromCharCode(b)).join(""),
  ).toBe(true);
  let calls = 0;
  expect(await encodeFile(data, () => ++calls < 3)).toBe(undefined);
  expect(calls).toBe(3);
});

test("live cursors keep scalars across notifications, detached slots stop receiving work", () => {
  const text = new LiveText();
  let updates = 0;
  const stop = text.subscribe(() => updates++);
  const start = "x".repeat(2047);
  text.append(start);
  const cursor = text.cursor;
  text.append("🌱中");
  text.notify();
  stop();
  text.append("\nend");
  text.notify();
  expect(updates).toBe(1);
  expect(text.since(cursor)).toBe("🌱中\nend");
  expect(text.tail()).toBe(`${start}🌱中\nend`);
  expect(text.full()).toBe(`${start}🌱中\nend`);
});

test("capture decoding respects stop, preserves padding, and refuses an interior pad", async () => {
  const encoded = btoa(`${"abcdef".repeat(4096)}!`);
  const decoded = await decodeFrame(encoded, () => true);
  expect(decoded?.length).toBe(24577);
  expect(decoded?.at(-1)).toBe(33);
  let checks = 0;
  expect(await decodeFrame(encoded, () => ++checks < 2)).toBe(undefined);
  await expect(decodeFrame("AA==".repeat(3000), () => true)).rejects.toThrow(
    "Invalid media frame.",
  );
});
