import { expect, test } from "vitest";
import { Chunker, chunkSamples, Downsampler, level, speechRate } from "./pcm.ts";

const tone = (rate: number, hz: number, seconds: number, amplitude = 0.5) =>
  Float32Array.from(
    { length: Math.round(rate * seconds) },
    (_, i) => amplitude * Math.sin((2 * Math.PI * hz * i) / rate),
  );

const rms = (s: Float32Array) => Math.sqrt(s.reduce((sum, v) => sum + v * v, 0) / s.length);

test("any device rate comes out at 16 kHz, pushed in pieces as at once", () => {
  for (const rate of [48000, 44100, 22050, 8000]) {
    const input = tone(rate, 300, 1);
    const whole = new Downsampler(rate).push(input);
    expect(Math.abs(whole.length - speechRate)).toBeLessThanOrEqual(1);
    const pieces = new Downsampler(rate);
    const parts: number[] = [];
    for (let i = 0; i < input.length; i += 128) parts.push(...pieces.push(input.slice(i, i + 128)));
    expect(parts.length).toBe(whole.length);
    expect(parts[parts.length - 1]).toBeCloseTo(whole[whole.length - 1]!, 5);
  }
});

test("speech passes, and what 16 kHz cannot carry is damped", () => {
  const speech = new Downsampler(48000).push(tone(48000, 300, 1));
  expect(rms(speech.subarray(100))).toBeGreaterThan(0.3);
  // 15 kHz would fold back to 1 kHz.
  const above = new Downsampler(48000).push(tone(48000, 15000, 1));
  expect(rms(above.subarray(100))).toBeLessThan(0.1);
});

test("chunks are 100 ms of s16le, and the last whatever is left", () => {
  const chunks: Uint8Array[] = [];
  const c = new Chunker((pcm) => chunks.push(pcm));
  c.push(Float32Array.from({ length: chunkSamples + 3 }, (_, i) => (i === 0 ? 1 : -2)));
  c.flush();
  expect(chunks.map((ch) => ch.length)).toEqual([chunkSamples * 2, 6]);
  const view = new DataView(chunks[0]!.buffer);
  expect(view.getInt16(0, true)).toBe(32767);
  expect(view.getInt16(2, true)).toBe(-32767);
});

test("levels run from silence to full", () => {
  expect(level(new Float32Array(960))).toBe(0);
  expect(level(new Float32Array(960).fill(1))).toBe(1);
  const quiet = level(tone(48000, 300, 0.02, 0.01));
  expect(quiet).toBeGreaterThan(0);
  expect(quiet).toBeLessThan(level(tone(48000, 300, 0.02, 0.5)));
});
