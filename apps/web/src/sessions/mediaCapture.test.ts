import { describe, expect, it } from "vitest";
import { filePart, parts, pcm } from "./mediaCapture.ts";

describe("pcm", () => {
  it("halves 48kHz to 24kHz, averaging, and clips what is too loud", () => {
    const out = pcm(new Float32Array([0.5, 0.5, 2, 2, -1, -0.5]), 48000);
    expect(out.rate).toBe(24000);
    const view = new DataView(out.data.buffer);
    expect([0, 1, 2].map((i) => view.getInt16(i * 2, true))).toEqual([16384, 32767, -24575]);
  });

  it("keeps a rate already low enough", () => {
    expect(pcm(new Float32Array(160), 16000)).toMatchObject({ rate: 16000, data: { length: 320 } });
  });
});

describe("parts", () => {
  it("sends a file in parts, the last marked, and an empty one as one", async () => {
    const got: { size: number; last: boolean }[] = [];
    for await (const p of parts(new Blob([new Uint8Array(filePart * 2 + 1)])))
      got.push({ size: p.data.length, last: p.last });
    expect(got).toEqual([
      { size: filePart, last: false },
      { size: filePart, last: false },
      { size: 1, last: true },
    ]);
    const empty = [];
    for await (const p of parts(new Blob([]))) empty.push(p.last);
    expect(empty).toEqual([true]);
  });
});
