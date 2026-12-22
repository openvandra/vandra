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

// backlog is the decode queue at which pieces come faster than they are
// decoded. A burst, as a link lets go of what a lost packet held back,
// is caught up: every piece is decoded and only the newest picture is
// drawn. A backlog that lasts catchUp, or reaches maxBacklog, drops what
// is queued for a fresh key piece: decoding stale video makes input feel
// disconnected.
const backlog = 6;
export const catchUp = 1000;
export const maxBacklog = 60;

// stallAfter is how long pieces it can decode may keep coming with no
// new picture before a key piece is asked for; reopenAfter, how long the
// picture may then still stand still, from when that key piece came,
// before the view opens again. keyWait is how long a key piece asked for
// may take to come, behind what the link already holds, before it does.
export const stallAfter = 5000;
export const reopenAfter = 5000;
export const keyWait = 15000;

// VideoClock is when the picture is shown: at the display's next frame.
export type VideoClock = {
  now(): number;
  frame(draw: () => void): number;
  cancel(id: number): void;
};

const displayClock: VideoClock = {
  now: () => performance.now(),
  frame: (draw) => requestAnimationFrame(draw),
  cancel: (id) => cancelAnimationFrame(id),
};

// VideoStats count what became of a view's pieces, for measuring it.
export type VideoStats = {
  pieces: number;
  decoded: number;
  drawn: number;
  // superseded were decoded but replaced before the display drew them.
  superseded: number;
  // backlogs dropped queued pieces; stalls asked for a key piece as the
  // picture stood still; reopened gave up on the view; errors are the
  // decoder's, lastError the latest of them.
  backlogs: number;
  stalls: number;
  reopened: number;
  errors: number;
  lastError: string;
};

// RemoteVideo decodes a page's video onto its canvas, at the display's
// pace: drawn tells of its first picture, failed that it cannot go on, so
// the view opens again and starts from a key piece. While it is watched,
// a picture that stands still while pieces it can decode keep coming asks
// for a key piece, then gives up; so does a key piece that never comes.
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
    errors: 0,
    lastError: "",
  };
  #decoder: VideoDecoder | undefined;
  #configured: string | undefined;
  #drawn = false;
  #closed = false;
  // latest is the newest picture not yet drawn; frame, the display frame
  // that draws it.
  #latest: VideoFrame | undefined;
  #frame: number | undefined;
  // watched says someone looks at it: only then is it watched for stalls.
  #watched = true;
  // stuck is since when pieces came with no picture since; keySince,
  // since when a key piece asked for is waited for; stalled, that one was
  // asked for as the picture stood still.
  #stuck: number | undefined;
  #keySince: number | undefined;
  #stalled = false;
  // behind is since when the decoder has had a backlog.
  #behind: number | undefined;

  constructor(
    private readonly drawn: () => void,
    private readonly failed: () => void,
    private readonly keyframe: () => void,
    private readonly clock: VideoClock = displayClock,
  ) {}

  // watch says whether anyone looks at the picture: the panel shows it
  // and the page is visible. Unwatched, nothing is drawn, so nothing is
  // timed; watched again, it is timed anew.
  watch(on: boolean): void {
    if (on === this.#watched) return;
    this.#watched = on;
    this.#stuck = undefined;
    this.#stalled = false;
    if (this.#keySince !== undefined) this.#keySince = this.clock.now();
  }

  piece(v: BrowserVideo): void {
    if (this.#closed) return;
    this.stats.pieces++;
    const now = this.clock.now();
    // Delta pieces cannot be skipped independently: past a burst, reset
    // and ask the source for a fresh key frame, keeping the last picture.
    const queued = this.#decoder?.decodeQueueSize ?? 0;
    if (queued < backlog) this.#behind = undefined;
    else {
      this.#behind ??= now;
      if (queued >= maxBacklog || now - this.#behind >= catchUp) {
        this.stats.backlogs++;
        this.#restart(now);
      }
    }
    const next = videoStep(this.#configured, v);
    if (next.step === "configure") {
      // The key piece waited for: it has its time to be drawn.
      this.#keySince = undefined;
      this.#stuck = undefined;
    } else if (this.#watched && !this.#onTime(now)) return;
    if (next.step === "drop") return;
    try {
      if (next.step === "configure") {
        this.#decoder ??= new VideoDecoder({
          output: (frame) => this.#output(frame),
          error: (e) => this.#error(e),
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
    } catch (e) {
      this.#error(e);
    }
  }

  // #onTime says whether a piece goes on to the decoder, after a picture
  // that stood still: a key piece asked for may take keyWait to come;
  // else pieces with no picture ask for one after stallAfter, then, once
  // it came, give up after reopenAfter.
  #onTime(now: number): boolean {
    if (this.#keySince !== undefined) {
      if (now - this.#keySince < keyWait) return true;
      this.#reopen();
      return false;
    }
    this.#stuck ??= now;
    const still = now - this.#stuck;
    if (!this.#stalled && still >= stallAfter) {
      this.#stalled = true;
      this.stats.stalls++;
      this.#restart(now);
      return false;
    }
    if (this.#stalled && still >= reopenAfter) {
      this.#reopen();
      return false;
    }
    return true;
  }

  // #restart drops what is queued and waits for a key piece.
  #restart(now: number): void {
    if (this.#decoder?.state === "configured") this.#decoder.reset();
    this.#configured = undefined;
    this.#stuck = undefined;
    this.#behind = undefined;
    this.#keySince = now;
    this.keyframe();
  }

  #reopen(): void {
    this.stats.reopened++;
    this.#fail();
  }

  #error(e: unknown): void {
    this.stats.errors++;
    this.stats.lastError = e instanceof Error ? `${e.name}: ${e.message}` : String(e);
    this.#fail();
  }

  #output(frame: VideoFrame): void {
    if (this.#closed) {
      frame.close();
      return;
    }
    this.stats.decoded++;
    // A picture came: the decoder is not stuck, whenever it is drawn.
    this.#stuck = undefined;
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
    if (!frame) return;
    let drew = false;
    try {
      if (this.#closed) return;
      const c = this.canvas;
      const context = c.getContext("2d");
      if (!context) return;
      if (c.width !== frame.displayWidth || c.height !== frame.displayHeight) {
        c.width = frame.displayWidth;
        c.height = frame.displayHeight;
      }
      context.drawImage(frame, 0, 0, c.width, c.height);
      drew = true;
    } catch {
      // Not drawn: it counts as no picture.
    } finally {
      frame.close();
    }
    if (!drew) return;
    this.stats.drawn++;
    this.#stuck = undefined;
    this.#stalled = false;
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
