// Speech as dictation sends it: 16 kHz, mono, signed 16-bit little-endian,
// in chunks of about 100 ms.

export const speechRate = 16000;
// chunkSamples is how many samples one chunk carries: 100 ms.
export const chunkSamples = speechRate / 10;

// Downsampler turns a stream of samples at one rate into speech's. It
// averages over the samples one output stands for, so that what speech
// cannot carry folds away rather than in, and interpolates between those
// averages: any rate in, not only a whole multiple.
export class Downsampler {
  readonly #step: number;
  // The last width samples in, and their sum: a moving average.
  readonly #window: Float32Array;
  #at = 0;
  #sum = 0;
  // n is how many samples have come in; next where, among them, the next
  // one out falls; previous the average at sample n - 1.
  #n = 0;
  #next = 0;
  #previous = 0;

  constructor(rate: number) {
    this.#step = rate / speechRate;
    this.#window = new Float32Array(Math.max(1, Math.round(this.#step)));
  }

  // push takes samples in, from -1 to 1, and returns those out.
  push(input: Float32Array): Float32Array {
    const out = new Float32Array(Math.ceil(input.length / this.#step) + 1);
    let k = 0;
    const width = this.#window.length;
    for (let i = 0; i < input.length; i++) {
      const sample = input[i] ?? 0;
      this.#sum += sample - (this.#window[this.#at] ?? 0);
      this.#window[this.#at] = sample;
      this.#at = (this.#at + 1) % width;
      const average = this.#sum / width;
      while (this.#next <= this.#n) {
        const fraction = this.#next - (this.#n - 1);
        out[k++] = this.#previous + (average - this.#previous) * fraction;
        this.#next += this.#step;
      }
      this.#previous = average;
      this.#n++;
    }
    return out.subarray(0, k);
  }
}

// Chunker gathers samples into chunks of chunkSamples, as s16le bytes.
export class Chunker {
  #held = new Uint8Array(chunkSamples * 2);
  #at = 0;

  constructor(readonly onChunk: (pcm: Uint8Array) => void) {}

  push(samples: Float32Array) {
    const view = new DataView(this.#held.buffer);
    for (let i = 0; i < samples.length; i++) {
      const v = Math.max(-1, Math.min(1, samples[i] ?? 0));
      view.setInt16(this.#at, Math.round(v * 32767), true);
      this.#at += 2;
      if (this.#at === this.#held.length) this.#emit();
    }
  }

  // flush sends what is held, a chunk shorter than the others.
  flush() {
    if (this.#at > 0) this.#emit();
  }

  #emit() {
    this.onChunk(this.#held.slice(0, this.#at));
    this.#held = new Uint8Array(chunkSamples * 2);
    this.#at = 0;
  }
}

// level is how loud samples are, from 0 for silence to 1, by their RMS
// on a scale of 60 dB.
export function level(samples: Float32Array): number {
  if (samples.length === 0) return 0;
  let sum = 0;
  for (const s of samples) sum += s * s;
  const rms = Math.sqrt(sum / samples.length);
  if (rms <= 0) return 0;
  return Math.max(0, Math.min(1, (20 * Math.log10(rms) + 60) / 60));
}
