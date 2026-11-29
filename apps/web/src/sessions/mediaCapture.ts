// What a remote page hears and sees of this device: its microphone as
// 16-bit PCM, its camera as JPEGs, or a file sent whole.

// chunkMs is how much sound one message carries.
const chunkMs = 40;
// The camera's pictures: at most this wide, this often.
const pictureWidth = 640;
const pictureRate = 15;
// filePart is how much of a file one message carries.
export const filePart = 256 * 1024;

// pcm is samples at rate as 16-bit little-endian mono, averaged down by
// a whole factor to at most 24kHz, which speech needs no more than; it
// returns the bytes and their rate.
export function pcm(samples: Float32Array, rate: number): { data: Uint8Array; rate: number } {
  const factor = Math.max(1, Math.floor(rate / 24000));
  const n = Math.floor(samples.length / factor);
  const data = new Uint8Array(n * 2);
  const view = new DataView(data.buffer);
  for (let i = 0; i < n; i++) {
    let sum = 0;
    for (let j = 0; j < factor; j++) sum += samples[i * factor + j] ?? 0;
    const v = Math.max(-1, Math.min(1, sum / factor));
    view.setInt16(i * 2, Math.round(v * 32767), true);
  }
  return { data, rate: rate / factor };
}

// MediaDevice is one of this device's microphones or cameras.
export type MediaDevice = { id: string; label: string };

// devicesOf lists this device's microphones or cameras, named by their
// labels where the browser gives them.
export async function devicesOf(video: boolean): Promise<MediaDevice[]> {
  const kind = video ? "videoinput" : "audioinput";
  const all = await navigator.mediaDevices?.enumerateDevices().catch(() => []);
  return (all ?? [])
    .filter((d) => d.kind === kind)
    .map((d, i) => ({ id: d.deviceId, label: d.label || `${i + 1}` }));
}

export type Capture = { stop: () => void };

const tap = `class Tap extends AudioWorkletProcessor {
  process(inputs) { const c = inputs[0] && inputs[0][0]; if (c) this.port.postMessage(c.slice(0)); return true; }
}
registerProcessor("vandra-tap", Tap);`;

// captureAudio sends what microphone device hears, every 40ms.
export async function captureAudio(
  device: string | undefined,
  send: (data: Uint8Array, rate: number) => void,
): Promise<Capture> {
  const stream = await navigator.mediaDevices.getUserMedia({
    audio: device ? { deviceId: { exact: device } } : true,
  });
  const context = new AudioContext();
  try {
    const module = URL.createObjectURL(new Blob([tap], { type: "text/javascript" }));
    await context.audioWorklet.addModule(module);
    URL.revokeObjectURL(module);
    const source = context.createMediaStreamSource(stream);
    const node = new AudioWorkletNode(context, "vandra-tap");
    // Pulled by the output, silent, so it runs.
    const mute = context.createGain();
    mute.gain.value = 0;
    source.connect(node).connect(mute).connect(context.destination);
    const size = Math.round((context.sampleRate * chunkMs) / 1000);
    let held = new Float32Array(size);
    let at = 0;
    node.port.onmessage = ({ data }: MessageEvent<Float32Array>) => {
      for (let i = 0; i < data.length; i++) {
        held[at++] = data[i] ?? 0;
        if (at === size) {
          const out = pcm(held, context.sampleRate);
          send(out.data, out.rate);
          held = new Float32Array(size);
          at = 0;
        }
      }
    };
    if (context.state === "suspended") await context.resume();
  } catch (e) {
    for (const track of stream.getTracks()) track.stop();
    void context.close();
    throw e;
  }
  return {
    stop: () => {
      for (const track of stream.getTracks()) track.stop();
      void context.close();
    },
  };
}

// captureVideo sends what camera device sees, 15 pictures a second at
// most, none while the one before is still being made.
export async function captureVideo(
  device: string | undefined,
  send: (jpeg: Uint8Array) => void,
): Promise<Capture> {
  const stream = await navigator.mediaDevices.getUserMedia({
    video: {
      ...(device ? { deviceId: { exact: device } } : {}),
      width: { ideal: pictureWidth },
    },
  });
  const video = document.createElement("video");
  video.muted = true;
  video.playsInline = true;
  video.srcObject = stream;
  try {
    await video.play();
  } catch (e) {
    for (const track of stream.getTracks()) track.stop();
    throw e;
  }
  const canvas = document.createElement("canvas");
  let busy = false;
  const timer = setInterval(() => {
    if (busy || !video.videoWidth) return;
    const scale = Math.min(1, pictureWidth / video.videoWidth);
    canvas.width = Math.round(video.videoWidth * scale);
    canvas.height = Math.round(video.videoHeight * scale);
    canvas.getContext("2d")?.drawImage(video, 0, 0, canvas.width, canvas.height);
    busy = true;
    canvas.toBlob(
      (blob) => {
        if (!blob) {
          busy = false;
          return;
        }
        void blob.arrayBuffer().then((b) => {
          busy = false;
          send(new Uint8Array(b));
        });
      },
      "image/jpeg",
      0.7,
    );
  }, 1000 / pictureRate);
  return {
    stop: () => {
      clearInterval(timer);
      for (const track of stream.getTracks()) track.stop();
      video.srcObject = null;
    },
  };
}

// parts is file in parts of filePart bytes, the last marked so.
export async function* parts(file: Blob): AsyncGenerator<{ data: Uint8Array; last: boolean }> {
  if (file.size === 0) {
    yield { data: new Uint8Array(), last: true };
    return;
  }
  for (let at = 0; at < file.size; at += filePart) {
    const data = new Uint8Array(await file.slice(at, at + filePart).arrayBuffer());
    yield { data, last: at + filePart >= file.size };
  }
}
