import type { BrowserVideo } from "@vandra/app";

// STREAM_CODECS are the codecs the Node streams pages in: H.264, where
// its machine encodes it, else VP9. H.264 comes in Annex B, needing no
// description.
const STREAM_CODECS = ["avc1.640034", "vp09.00.10.08", "av01.0.08M.08"];

let decodable: Promise<string[]> | undefined;

// videoCodecs are the codecs this browser decodes of those pages stream
// in: none where it has no decoder, so pages come in frames.
export function videoCodecs(): Promise<string[]> {
  decodable ??= (async () => {
    if (typeof VideoDecoder === "undefined" || typeof EncodedVideoChunk === "undefined") return [];
    const supported = await Promise.all(
      STREAM_CODECS.map((codec) =>
        VideoDecoder.isConfigSupported({ codec }).then(
          (r) => r.supported === true,
          () => false,
        ),
      ),
    );
    return STREAM_CODECS.filter((_, i) => supported[i]);
  })();
  return decodable;
}

type Piece = Pick<BrowserVideo, "codec" | "key" | "codedWidth" | "codedHeight">;

// videoStep is what a piece does to a decoder configured as configured:
// a key piece of another codec or size configures it first; a piece
// before any key piece, or of another configuration, is of no use.
export function videoStep(
  configured: string | undefined,
  v: Piece,
): { step: "configure"; config: string } | { step: "decode" | "drop" } {
  const config = `${v.codec} ${v.codedWidth}x${v.codedHeight}`;
  if (v.key && config !== configured) return { step: "configure", config };
  if (config !== configured) return { step: "drop" };
  return { step: "decode" };
}

// backlog is the decode queue at which queued pieces are dropped for a
// fresh key piece: decoding stale video makes input feel disconnected.
const backlog = 6;

// stallAfter is how long pieces may keep coming with no new picture
// before a key piece is asked for; reopenAfter, after that, before the
// view opens again.
export const stallAfter = 2000;
export const reopenAfter = 3000;

// VideoClock is when the picture is shown: at the display's next frame,
// while the page is visible.
export type VideoClock = {
  now(): number;
  frame(draw: () => void): number;
  cancel(id: number): void;
  visible(): boolean;
};

const displayClock: VideoClock = {
  now: () => performance.now(),
  frame: (draw) => requestAnimationFrame(draw),
  cancel: (id) => cancelAnimationFrame(id),
  visible: () => document.visibilityState === "visible",
};

// VideoStats count what became of a view's pieces, for measuring it.
export type VideoStats = {
  pieces: number;
  decoded: number;
  drawn: number;
  // superseded were decoded but replaced before the display drew them.
  superseded: number;
  // backlogs dropped queued pieces; stalls asked for a key piece as the
  // picture stood still; reopened gave up on the view.
  backlogs: number;
  stalls: number;
  reopened: number;
};

// RemoteVideo decodes a page's video onto its canvas, at the display's
// pace: drawn tells of its first picture, failed that it cannot go on, so
// the view opens again and starts from a key piece. A picture that stands
// still while pieces come asks for a key piece, then gives up.
export class RemoteVideo {
  readonly canvas: HTMLCanvasElement = document.createElement("canvas");
  readonly stats: VideoStats = {
    pieces: 0,
    decoded: 0,
    drawn: 0,
    superseded: 0,
    backlogs: 0,
    stalls: 0,
    reopened: 0,
  };
  #decoder: VideoDecoder | undefined;
  #configured: string | undefined;
  #drawn = false;
  #closed = false;
  // latest is the newest picture not yet drawn; frame, the display frame
  // that draws it.
  #latest: VideoFrame | undefined;
  #frame: number | undefined;
  // waiting is since when pieces came with no picture drawn; asked, that
  // a key piece was asked for since.
  #waiting: number | undefined;
  #asked = false;

  constructor(
    private readonly drawn: () => void,
    private readonly failed: () => void,
    private readonly keyframe: () => void,
    private readonly clock: VideoClock = displayClock,
  ) {}

  piece(v: BrowserVideo): void {
    if (this.#closed) return;
    this.stats.pieces++;
    if (!this.#watch()) return;
    // Delta pieces cannot be skipped independently: reset and ask the
    // source for a fresh key frame while keeping the last picture.
    if ((this.#decoder?.decodeQueueSize ?? 0) >= backlog) {
      this.stats.backlogs++;
      this.#restart();
    }
    const next = videoStep(this.#configured, v);
    if (next.step === "drop") return;
    try {
      if (next.step === "configure") {
        this.#decoder ??= new VideoDecoder({
          output: (frame) => this.#output(frame),
          error: () => this.#fail(),
        });
        this.#decoder.configure({
          codec: v.codec,
          codedWidth: v.codedWidth,
          codedHeight: v.codedHeight,
          optimizeForLatency: true,
        });
        this.#configured = next.config;
      }
      this.#decoder?.decode(
        new EncodedVideoChunk({
          type: v.key ? "key" : "delta",
          timestamp: Number(v.timestamp),
          data: v.data,
        }),
      );
    } catch {
      this.#fail();
    }
  }

  // #watch says whether the view goes on, after a picture that stood
  // still while pieces came: first a key piece is asked for, then the
  // view opens again. A hidden page draws nothing, so is not watched.
  #watch(): boolean {
    const now = this.clock.now();
    if (!this.clock.visible() || this.#waiting === undefined) {
      this.#waiting = now;
      this.#asked = false;
      return true;
    }
    const still = now - this.#waiting;
    if (!this.#asked && still >= stallAfter) {
      this.#asked = true;
      this.stats.stalls++;
      this.#restart();
    } else if (this.#asked && still >= stallAfter + reopenAfter) {
      this.stats.reopened++;
      this.#fail();
      return false;
    }
    return true;
  }

  // #restart drops what is queued and waits for a key piece.
  #restart(): void {
    if (this.#decoder?.state === "configured") this.#decoder.reset();
    this.#configured = undefined;
    this.keyframe();
  }

  #output(frame: VideoFrame): void {
    if (this.#closed) {
      frame.close();
      return;
    }
    this.stats.decoded++;
    if (this.#latest) {
      this.#latest.close();
      this.stats.superseded++;
    }
    this.#latest = frame;
    this.#frame ??= this.clock.frame(() => this.#draw());
  }

  #draw(): void {
    this.#frame = undefined;
    const frame = this.#latest;
    this.#latest = undefined;
    if (!frame || this.#closed) {
      frame?.close();
      return;
    }
    const c = this.canvas;
    if (c.width !== frame.displayWidth || c.height !== frame.displayHeight) {
      c.width = frame.displayWidth;
      c.height = frame.displayHeight;
    }
    c.getContext("2d")?.drawImage(frame, 0, 0, c.width, c.height);
    frame.close();
    this.stats.drawn++;
    this.#waiting = undefined;
    if (!this.#drawn) {
      this.#drawn = true;
      this.drawn();
    }
  }

  #fail(): void {
    if (this.#closed) return;
    this.close();
    this.failed();
  }

  close(): void {
    this.#closed = true;
    if (this.#frame !== undefined) this.clock.cancel(this.#frame);
    this.#frame = undefined;
    this.#latest?.close();
    this.#latest = undefined;
    if (this.#decoder && this.#decoder.state !== "closed") this.#decoder.close();
  }
}
