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

// RemoteVideo decodes a page's video onto its canvas: drawn tells of its
// first picture, failed that it cannot go on, so the view opens again
// and starts from a key piece.
export class RemoteVideo {
  readonly canvas: HTMLCanvasElement = document.createElement("canvas");
  #decoder: VideoDecoder | undefined;
  #configured: string | undefined;
  #drawn = false;
  #closed = false;

  constructor(
    private readonly drawn: () => void,
    private readonly failed: () => void,
    private readonly keyframe: () => void,
  ) {}

  piece(v: BrowserVideo): void {
    if (this.#closed) return;
    // Decoding stale video indefinitely makes input feel disconnected.
    // Delta pieces cannot be skipped independently: reset and ask the
    // source for a fresh key frame while keeping the last picture.
    if ((this.#decoder?.decodeQueueSize ?? 0) >= 6) {
      this.#decoder?.reset();
      this.#configured = undefined;
      this.keyframe();
    }
    const next = videoStep(this.#configured, v);
    if (next.step === "drop") return;
    try {
      if (next.step === "configure") {
        this.#decoder ??= new VideoDecoder({
          output: (frame) => this.#draw(frame),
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

  #draw(frame: VideoFrame): void {
    if (this.#closed) {
      frame.close();
      return;
    }
    const c = this.canvas;
    if (c.width !== frame.displayWidth || c.height !== frame.displayHeight) {
      c.width = frame.displayWidth;
      c.height = frame.displayHeight;
    }
    c.getContext("2d")?.drawImage(frame, 0, 0, c.width, c.height);
    frame.close();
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
    if (this.#decoder && this.#decoder.state !== "closed") this.#decoder.close();
  }
}
