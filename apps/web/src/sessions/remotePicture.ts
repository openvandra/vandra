import type { BrowserFrame, BrowserVideo } from "@vandra/app";
import type { BrowserRemote } from "@/components/browser";
import { RemoteVideo } from "./remoteVideo.ts";

// PictureVideo is what a picture needs of its video.
export type PictureVideo = Pick<RemoteVideo, "canvas" | "piece" | "watch" | "close">;

type MakeVideo = (drawn: () => void, failed: () => void, keyframe: () => void) => PictureVideo;

// RemotePicture is a view's picture on remote: its video while it
// streams as video, its JPEG frames while it streams in frames. A frame
// ends the video before it, so a picture the video had yet to draw does
// not cover it.
export class RemotePicture {
  #video: PictureVideo | undefined;
  // urls are the frames' pictures, the one before kept until the next is
  // decoded.
  #urls: string[] = [];
  #watched = true;

  constructor(
    private readonly remote: BrowserRemote,
    // show shows remote as it is now.
    private readonly show: () => void,
    // failed says the video cannot go on: the view opens again.
    private readonly failed: () => void,
    private readonly keyframe: () => void,
    private readonly makeVideo: MakeVideo = (drawn, failed, keyframe) =>
      new RemoteVideo(drawn, failed, keyframe),
  ) {}

  video(v: BrowserVideo): void {
    if (!this.#video) {
      const drawing = this.makeVideo(
        () => {
          if (this.#video !== drawing) return;
          // Shown once it has a picture; the frame before stays till then.
          this.remote.frame = { canvas: drawing.canvas, width: v.width, height: v.height };
          this.show();
        },
        () => {
          if (this.#video === drawing) this.#video = undefined;
          this.failed();
        },
        this.keyframe,
      );
      drawing.watch(this.#watched);
      this.#video = drawing;
    }
    const f = this.remote.frame;
    if (f?.canvas && (f.width !== v.width || f.height !== v.height)) {
      this.remote.frame = { canvas: f.canvas, width: v.width, height: v.height };
      this.show();
    }
    this.#video.piece(v);
  }

  // frame shows a JPEG frame, once the caller shows remote.
  frame(f: BrowserFrame): void {
    this.#video?.close();
    this.#video = undefined;
    const src = URL.createObjectURL(
      new Blob([f.jpeg as Uint8Array<ArrayBuffer>], { type: "image/jpeg" }),
    );
    this.#urls.push(src);
    while (this.#urls.length > 2) URL.revokeObjectURL(this.#urls.shift() as string);
    this.remote.frame = { src, width: f.width, height: f.height };
  }

  // watch says whether anyone looks at the picture.
  watch(on: boolean): void {
    this.#watched = on;
    this.#video?.watch(on);
  }

  // end ends the video: the next view's starts anew, from its key piece.
  end(): void {
    this.#video?.close();
    this.#video = undefined;
  }

  close(): void {
    this.end();
    for (const src of this.#urls.splice(0)) URL.revokeObjectURL(src);
  }
}
