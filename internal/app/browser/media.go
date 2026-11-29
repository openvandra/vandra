package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strconv"
)

// mediaEvent is how the media script tells the helper, across worlds,
// that the page asks for a microphone or camera, or is done with them.
const mediaEvent = "vandramedia"

// media gives a page of this machine or its network a microphone and a
// camera fed by the Node: getUserMedia asks it, and answered, gives
// tracks it writes what it is sent into, or plays a file in. Other pages
// keep the browser's own, which has none: their sites could tell a
// function replaced. Main frame only, as the helper.
const media = `(() => {
  const host = location.hostname.replace(/^\[|\]$/g, "");
  const local = host === "localhost" || host.endsWith(".localhost") || host.endsWith(".local") ||
    host === "::1" || /^127\./.test(host) || /^10\./.test(host) || /^192\.168\./.test(host) ||
    /^172\.(1[6-9]|2\d|3[01])\./.test(host) || /^169\.254\./.test(host) ||
    /^100\.(6[4-9]|[7-9]\d|1[01]\d|12[0-7])\./.test(host) || /^f[cd][0-9a-f]{2}:/i.test(host) || /^fe80:/i.test(host);
  const devices = navigator.mediaDevices;
  if (!local || !devices || window.top !== window || window.__vandraMedia) return;
  const tell = (m) => document.dispatchEvent(new CustomEvent("` + mediaEvent + `", { detail: JSON.stringify(m) }));
  const bytes = (b64) => Uint8Array.from(atob(b64), (c) => c.charCodeAt(0));
  const waiting = new Map();
  let asked = 0;
  let granted = false;
  // Tracks handed out, each a generator written to: from the viewer's
  // device ("device") or a file played over and over ("file").
  const tracks = [];
  const files = {};
  const make = (kind, source) => {
    const track = new MediaStreamTrackGenerator({ kind });
    tracks.push({ track, kind, source, writer: track.writable.getWriter(), at: 0 });
    return track;
  };
  const live = (kind, source) => tracks.filter((t) => t.kind === kind && t.source === source && t.track.readyState === "live");
  const writeAudio = (kind, source, samples, rate) => {
    for (const t of live(kind, source)) {
      const data = new AudioData({ format: "s16", sampleRate: rate, numberOfFrames: samples.length, numberOfChannels: 1, timestamp: t.at, data: samples });
      t.at += (samples.length * 1e6) / rate;
      t.writer.write(data).catch(() => data.close());
    }
  };
  const writeVideo = async (source, picture) => {
    const to = live("video", source);
    if (!to.length) return;
    const bitmap = await createImageBitmap(picture);
    const timestamp = Math.round(performance.now() * 1000);
    for (const t of to) {
      const frame = new VideoFrame(bitmap, { timestamp });
      t.writer.write(frame).catch(() => frame.close());
    }
    bitmap.close();
  };
  // A file plays in steps of 20ms of sound, or its video's frames.
  const play = {
    async audio(data) {
      const buffer = await new OfflineAudioContext(1, 1, 48000).decodeAudioData(data.buffer);
      const rate = buffer.sampleRate;
      const channel = buffer.getChannelData(0);
      const step = Math.round(rate / 50);
      let at = 0;
      const timer = setInterval(() => {
        const samples = new Int16Array(step);
        for (let i = 0; i < step; i++) {
          samples[i] = Math.max(-1, Math.min(1, channel[(at + i) % channel.length])) * 32767;
        }
        at = (at + step) % channel.length;
        writeAudio("audio", "file", samples, rate);
      }, 20);
      return () => clearInterval(timer);
    },
    async video(data, type) {
      const element = document.createElement("video");
      element.muted = true;
      element.loop = true;
      element.playsInline = true;
      element.src = URL.createObjectURL(new Blob([data], { type }));
      await element.play();
      const timer = setInterval(() => {
        if (element.readyState >= 2) writeVideo("file", element);
      }, 1000 / 30);
      return () => {
        clearInterval(timer);
        element.pause();
        URL.revokeObjectURL(element.src);
      };
    },
  };
  Object.defineProperty(window, "__vandraMedia", { value: {
    answer(id, audio, video, refusal) {
      const p = waiting.get(id);
      if (!p) return;
      waiting.delete(id);
      if (refusal) {
        p.reject(new DOMException(refusal === "NotFoundError" ? "Requested device not found" : "Permission denied", refusal));
        return;
      }
      granted = true;
      const handed = [];
      if (audio) handed.push(make("audio", audio));
      if (video) handed.push(make("video", video));
      p.resolve(new MediaStream(handed));
    },
    audio(b64, rate) {
      const raw = bytes(b64);
      writeAudio("audio", "device", new Int16Array(raw.buffer, 0, raw.length >> 1), rate);
    },
    video(b64) {
      writeVideo("device", new Blob([bytes(b64)], { type: "image/jpeg" })).catch(() => {});
    },
    async load(kind, b64, type) {
      files[kind]?.();
      files[kind] = await play[kind](bytes(b64), type);
    },
    end() {
      for (const t of tracks.splice(0)) t.track.stop();
      for (const kind of Object.keys(files)) { files[kind](); delete files[kind]; }
    },
  } });
  devices.getUserMedia = function getUserMedia(constraints) {
    const audio = !!constraints?.audio;
    const video = !!constraints?.video;
    if (!audio && !video) return Promise.reject(new TypeError("At least one of audio and video must be requested"));
    return new Promise((resolve, reject) => {
      const id = String(++asked);
      waiting.set(id, { resolve, reject });
      tell({ t: "media", id, a: audio, v: video });
    });
  };
  const enumerate = devices.enumerateDevices.bind(devices);
  devices.enumerateDevices = async function enumerateDevices() {
    const device = (kind, label) => {
      const d = { deviceId: granted ? kind : "", groupId: granted ? "vandra" : "", kind, label: granted ? label : "" };
      return { ...d, toJSON: () => d };
    };
    const outputs = (await enumerate()).filter((d) => d.kind === "audiooutput");
    return [...outputs, device("audioinput", "Microphone"), device("videoinput", "Camera")];
  };
  // Once the page has stopped every track, the viewer stops sending.
  setInterval(() => {
    if (!tracks.length || tracks.some((t) => t.track.readyState === "live")) return;
    tracks.length = 0;
    tell({ t: "media-end" });
  }, 1000);
})();`

// MediaSource is where what a page hears or sees comes from.
type MediaSource string

const (
	MediaNone   MediaSource = ""
	MediaDevice MediaSource = "device"
	MediaFile   MediaSource = "file"
)

// AnswerMedia answers the page's asking id: the tracks it gets, or with
// refusal ("NotAllowedError", "NotFoundError") none.
func (p *Page) AnswerMedia(ctx context.Context, id string, audio, video MediaSource, refusal string) error {
	args, _ := json.Marshal([]string{id, string(audio), string(video), refusal})
	return p.media(ctx, "answer(..."+string(args)+")")
}

// FeedAudio passes 16-bit little-endian mono samples at rate to the
// page's microphone tracks.
func (p *Page) FeedAudio(ctx context.Context, pcm []byte, rate int) error {
	return p.media(ctx, "audio("+strconv.Quote(base64.StdEncoding.EncodeToString(pcm))+","+strconv.Itoa(rate)+")")
}

// FeedVideo passes a JPEG to the page's camera tracks.
func (p *Page) FeedVideo(ctx context.Context, jpeg []byte) error {
	return p.media(ctx, "video("+strconv.Quote(base64.StdEncoding.EncodeToString(jpeg))+")")
}

// LoadMedia plays data, a file of MIME type kind, over and over as the
// page's microphone, or with video its camera, for tracks of MediaFile.
func (p *Page) LoadMedia(ctx context.Context, video bool, kind string, data []byte) error {
	which := "audio"
	if video {
		which = "video"
	}
	return p.media(ctx, "load("+strconv.Quote(which)+","+strconv.Quote(base64.StdEncoding.EncodeToString(data))+","+strconv.Quote(kind)+")")
}

// EndMedia ends the page's microphone and camera tracks.
func (p *Page) EndMedia(ctx context.Context) error {
	return p.media(ctx, "end()")
}

// media calls the media script's method call, where it runs.
func (p *Page) media(ctx context.Context, call string) error {
	return p.Evaluate(ctx, "window.__vandraMedia && window.__vandraMedia."+call, nil)
}
