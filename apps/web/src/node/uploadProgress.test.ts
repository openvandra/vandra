import { expect, it } from "vitest";
import { withProgress } from "./uploadProgress.ts";

const read = async (s: ReadableStream<Uint8Array>) =>
  new Uint8Array(await new Response(s).arrayBuffer());

it("reads a file from where asked, telling how far only once it is sent", async () => {
  const told: (number | null)[] = [];
  const src = withProgress(new Blob([new Uint8Array(10).map((_, i) => i)]), (p) => told.push(p));
  expect(await read(src.open(0))).toHaveLength(10);
  expect(told).toEqual([null]);
  // Resumed past what the Node holds.
  expect(await read(src.open(6))).toEqual(Uint8Array.of(6, 7, 8, 9));
  expect(told.slice(1)).toEqual([0.6, 1]);
});

it("gives a file in pieces keywire takes, whatever the browser reads at once", async () => {
  // Chromium reads a file on disk in pieces of megabytes.
  const read = new ReadableStream<Uint8Array>({
    start(c) {
      c.enqueue(new Uint8Array(200 << 10));
      c.close();
    },
  });
  const file = { size: 200 << 10, slice: () => ({ stream: () => read }) } as unknown as Blob;
  const src = withProgress(file, () => {});
  const reader = src.open(0).getReader();
  let total = 0;
  for (let r = await reader.read(); !r.done; r = await reader.read()) {
    expect(r.value.length).toBeLessThanOrEqual(64 << 10);
    total += r.value.length;
  }
  expect(total).toBe(200 << 10);
});
