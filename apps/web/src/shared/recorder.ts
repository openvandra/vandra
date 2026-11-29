import { micHold } from "./micHold.ts";
import { Chunker, Downsampler, level } from "./pcm.ts";

// A worklet that hands the main thread its input, mono, about 20 ms at a
// time rather than every 128 frames.
const tap = `class Tap extends AudioWorkletProcessor {
  constructor() { super(); this.held = new Float32Array(Math.round(sampleRate / 50)); this.at = 0; }
  process(inputs) {
    const c = inputs[0] && inputs[0][0];
    if (!c) return true;
    for (let i = 0; i < c.length; i++) {
      this.held[this.at++] = c[i];
      if (this.at === this.held.length) { this.port.postMessage(this.held); this.held = new Float32Array(this.held.length); this.at = 0; }
    }
    return true;
  }
}
registerProcessor("vandra-dictation", Tap);`;

// Recording is the microphone recording.
export type Recording = {
  // stop sends what is held, as a last shorter chunk, and lets go of the
  // microphone, which stays open a while for the next take.
  stop: () => void;
};

// microphoneStream is input, a device id, or the default for "" or an
// input no longer there.
async function microphoneStream(input: string): Promise<MediaStream> {
  const audio = { channelCount: 1, echoCancellation: true, noiseSuppression: true };
  if (input) {
    try {
      return await navigator.mediaDevices.getUserMedia({
        audio: { ...audio, deviceId: { exact: input } },
      });
    } catch (e) {
      const name = e instanceof Error ? e.name : "";
      if (name !== "OverconstrainedError" && name !== "NotFoundError") throw e;
    }
  }
  return navigator.mediaDevices.getUserMedia({ audio });
}

// The microphone dictation records from, kept open between takes.
const hold = micHold({ open: microphoneStream });

// How long the microphone stays open after a take, for the next.
const lingerMs = 30_000;
// How long one warmed ahead of a take stays open without one.
const warmMs = 5_000;
// A device just opened may give silence for a while (seconds, on some);
// a take starts once it gives sound, or after this long of none, as a
// muted or silent input does.
const soundWaitMs = 3_000;
const silence = 0.0005;

// warmMicrophone opens input ahead of a take about to start.
export const warmMicrophone = (input: string) => hold.warm(input, warmMs);

// keepMicrophone keeps input open until the returned function is called.
export const keepMicrophone = (input: string) => hold.keep(input, lingerMs);

// openMicrophone is the input held open now, undefined while none is;
// subscribeMicrophone calls listener as it changes.
export const openMicrophone = () => hold.open();
export const subscribeMicrophone = (listener: () => void) => hold.subscribe(listener);

// record records the microphone, input ("" the default), as speech:
// onChunk has about 100 ms of it at a time, onLevel how loud it is about
// every 20 ms. It resolves once the microphone gives sound, so nothing
// said after is lost, and rejects with getUserMedia's own error, whose
// name says why.
export async function record(
  onChunk: (pcm: Uint8Array) => void,
  onLevel: (level: number) => void,
  input = "",
  mark: (step: string) => void = () => {},
): Promise<Recording> {
  // Made while the press that asked for it is still on, which Safari
  // needs to let it play. Its rate is the device's: Firefox will not
  // connect a microphone to a context at another.
  const context = new AudioContext();
  const resumed = context.resume();
  let taken = false;
  try {
    const stream = await hold.take(input);
    taken = true;
    mark("stream");
    const module = URL.createObjectURL(new Blob([tap], { type: "text/javascript" }));
    try {
      await context.audioWorklet.addModule(module);
    } finally {
      URL.revokeObjectURL(module);
    }
    mark("worklet");
    const source = context.createMediaStreamSource(stream);
    const node = new AudioWorkletNode(context, "vandra-dictation", {
      numberOfInputs: 1,
      numberOfOutputs: 1,
      channelCount: 1,
      channelCountMode: "explicit",
      channelInterpretation: "speakers",
    });
    // Pulled by the output, silent, so that it runs.
    const mute = context.createGain();
    mute.gain.value = 0;
    source.connect(node).connect(mute).connect(context.destination);
    const down = new Downsampler(context.sampleRate);
    const chunks = new Chunker(onChunk);
    let stopped = false;
    let heard: () => void = () => {};
    const sounding = new Promise<void>((resolve) => {
      heard = resolve;
      setTimeout(resolve, soundWaitMs);
    });
    let sound = false;
    node.port.onmessage = ({ data }: MessageEvent<Float32Array>) => {
      if (stopped) return;
      if (!sound) {
        if (!data.some((v) => Math.abs(v) > silence)) return;
        sound = true;
        mark("sound");
        heard();
      }
      onLevel(level(data));
      chunks.push(down.push(data));
    };
    void resumed.then(() => mark("resumed"));
    await Promise.all([resumed, sounding]);
    // Nothing heard in time: record what comes, silence included.
    sound = true;
    return {
      stop() {
        if (stopped) return;
        stopped = true;
        node.port.onmessage = null;
        chunks.flush();
        source.disconnect();
        void context.close();
        hold.done(lingerMs);
      },
    };
  } catch (e) {
    if (taken) hold.done(lingerMs);
    void context.close();
    throw e;
  }
}
