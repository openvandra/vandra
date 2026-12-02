// Encodes the pages the Node streams, and passes each piece to it by the
// binding it adds, "vandraCapture", as JSON:
// {tab, stream, codec, key, timestamp, width, height, data} for a piece,
// data in base64; {tab, stream, ended: true, error} once a stream ends;
// {tab, stream, slow: true} after a second of the page changing in which
// fewer than half its frames came out of the encoder, as an encoder
// dropping frames to keep within its bits does.
// stream is the id the Node started it with.
// A page is encoded while it changes, as the Node tells, for live
// milliseconds after; while it does not, once every idle.
const live = 300;
const idle = 1000;
const captures = new Map();

const tell = (m) => globalThis.vandraCapture?.(JSON.stringify(m));

const base64 = (bytes) => {
  if (bytes.toBase64) return bytes.toBase64();
  let s = "";
  for (let i = 0; i < bytes.length; i += 0x8000) {
    s += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  }
  return btoa(s);
};

// encoding is how a codec encodes a page: H.264 by the machine's
// encoder, which spares its processor; tuned for a page's text and edges.
const encoding = (codec, width, height, bitrate, fps) => ({
  codec,
  width,
  height,
  bitrate,
  framerate: fps,
  latencyMode: "realtime",
  contentHint: "detail",
  ...(codec.startsWith("avc1.")
    ? { hardwareAcceleration: "prefer-hardware", avc: { format: "annexb" } }
    : {}),
});

// start streams a tab by a stream the worker gave for it, at width by
// height device pixels, in the first of codecs this browser encodes so:
// a tab's stream is that size, whatever its page's.
globalThis.start = async (tab, stream, { id, width, height, fps, encode, bitrate, codecs }) => {
  let codec;
  for (const c of codecs) {
    try {
      const { supported } = await VideoEncoder.isConfigSupported(
        encoding(c, width, height, bitrate, fps),
      );
      if (supported) {
        codec = c;
        break;
      }
    } catch {}
  }
  if (!codec) throw new Error(`encodes none of ${codecs.join(", ")}`);
  const media = await navigator.mediaDevices.getUserMedia({
    video: {
      mandatory: {
        chromeMediaSource: "tab",
        chromeMediaSourceId: stream,
        maxWidth: width,
        maxHeight: height,
        maxFrameRate: fps,
        // Without it a tab the browser shows on no screen is captured
        // only every half second or so, however it moves.
        minFrameRate: fps,
      },
    },
  });
  const track = media.getVideoTracks()[0];
  const c = {
    id,
    track,
    bitrate,
    // fps is what it encodes at most; the tab is captured at the stream's
    // rate whatever it is, as fewer frames captured hold back fresh ones.
    fps: encode ?? fps,
    key: true,
    width: 0,
    height: 0,
    ended: false,
    until: performance.now() + live,
    sent: 0,
    // window counts the pieces out while the page changes throughout.
    window: { start: 0, changing: false, out: 0 },
  };
  const end = (error) => {
    if (c.ended) return;
    c.ended = true;
    if (captures.get(tab) === c) captures.delete(tab);
    track.stop();
    if (c.encoder.state !== "closed") c.encoder.close();
    tell({ tab, stream: id, ended: true, error: error ? String(error) : "" });
  };
  c.end = end;
  c.encoder = new VideoEncoder({
    output: (chunk) => {
      c.window.out++;
      const data = new Uint8Array(chunk.byteLength);
      chunk.copyTo(data);
      tell({
        tab,
        stream: id,
        codec,
        key: chunk.type === "key",
        timestamp: chunk.timestamp,
        width: c.width,
        height: c.height,
        data: base64(data),
      });
    },
    error: (e) => end(e),
  });
  c.configure = () => {
    if (!c.width) return;
    c.encoder.configure(encoding(codec, c.width, c.height, c.bitrate, c.fps));
    c.key = true;
  };
  captures.get(tab)?.end();
  captures.set(tab, c);
  track.addEventListener("ended", () => end());
  const reader = new MediaStreamTrackProcessor({ track }).readable.getReader();
  (async () => {
    for (;;) {
      const { value: frame, done } = await reader.read();
      if (done || c.ended) {
        frame?.close();
        break;
      }
      // Encoded only while the encoder keeps up: the latest goes next.
      const now = performance.now();
      const w = c.window;
      if (now >= c.until) w.changing = false;
      if (now - w.start >= 1000) {
        if (w.changing && w.out < (c.fps * (now - w.start)) / 2000)
          tell({ tab, stream: id, slow: true });
        c.window = { start: now, changing: now < c.until, out: 0 };
      }
      // A frame's time, less a little, as frames come not quite evenly.
      const spaced = now - c.sent >= 1000 / c.fps - 4;
      const due = spaced && (c.key || now < c.until || now - c.sent >= idle);
      if (due && c.encoder.encodeQueueSize < 2) {
        c.sent = now;
        if (frame.codedWidth !== c.width || frame.codedHeight !== c.height) {
          c.width = frame.codedWidth;
          c.height = frame.codedHeight;
          c.configure();
        }
        c.encoder.encode(frame, { keyFrame: c.key });
        c.key = false;
      }
      frame.close();
    }
    end();
  })().catch(end);
};

// changed says the tab's page changed: it is encoded for a while.
globalThis.changed = (tab, duration = live) => {
  const c = captures.get(tab);
  if (c) c.until = Math.max(c.until, performance.now() + duration);
};

// key has the next piece be one a viewer can start from.
globalThis.key = (tab) => {
  const c = captures.get(tab);
  if (c) c.key = true;
};

// rate sets the bits a second a stream aims at.
// rate and fps are of the stream the Node started as id: one started since
// is not changed for one before it.
globalThis.rate = (tab, id, bitrate) => {
  const c = captures.get(tab);
  if (!c || c.id !== id || c.bitrate === bitrate) return;
  c.bitrate = bitrate;
  c.configure();
};

// fps sets the frames a second a stream encodes at most.
globalThis.fps = (tab, id, n) => {
  const c = captures.get(tab);
  if (!c || c.id !== id || c.fps === n) return;
  c.fps = n;
  c.configure();
};

// stop ends a stream: a tab's is stopped before the worker gives another.
globalThis.stop = (tab) => captures.get(tab)?.end();

// The browser's clipboard, which a viewer's copy alone reaches: the Node
// marks it with a nonce, then takes what replaced it, each format within
// limits[type] bytes, null if nothing did; it clears it after.
globalThis.clipboardMark = (nonce) => navigator.clipboard.writeText(nonce);

globalThis.clipboardTake = async (nonce, limits) => {
  const formats = {};
  const [item] = await navigator.clipboard.read();
  for (const type of item ? Object.keys(limits) : []) {
    if (!item.types.includes(type)) continue;
    const blob = await item.getType(type);
    if (blob.size > limits[type]) continue;
    formats[type] = type.startsWith("text/")
      ? await blob.text()
      : base64(new Uint8Array(await blob.arrayBuffer()));
  }
  return formats["text/plain"] === nonce ? null : formats;
};
