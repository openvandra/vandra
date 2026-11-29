import type { WholeBlobs } from "../node/blobs.ts";
import type { ToolImage } from "./model.ts";

// kept bounds the images held as object URLs.
const kept = 64;

// SHOWN is the side, in pixels, images are read at where a conversation
// shows them, smaller than they are: the Node sends a copy that size.
export const SHOWN = 512;

// ImageCache reads images once and holds them as object URLs, the latest
// few and those still shown; a failed read is tried again when next asked
// for. An image is read whole, or no wider nor taller than a fit, each held
// apart.
export class ImageCache {
  readonly #client: WholeBlobs;
  readonly #urls = new Map<string, Promise<string>>();
  // How many show each image: a revoked URL shows nothing, so one shown is
  // not let go of, however many are.
  readonly #shown = new Map<string, number>();

  constructor(client: WholeBlobs) {
    this.#client = client;
  }

  close(): void {
    for (const url of this.#urls.values()) url.then(URL.revokeObjectURL, () => {});
    this.#urls.clear();
    this.#shown.clear();
  }

  // show keeps image, at fit, while something shows it; the function it
  // returns says it no longer does. One no longer shown goes when others
  // are read, not at once, so it may be shown again as it was.
  show(image: ToolImage, fit = 0): () => void {
    const k = key(image, fit);
    this.#shown.set(k, (this.#shown.get(k) ?? 0) + 1);
    let showing = true;
    return () => {
      if (!showing) return;
      showing = false;
      const n = (this.#shown.get(k) ?? 1) - 1;
      if (n > 0) this.#shown.set(k, n);
      else this.#shown.delete(k);
    };
  }

  // has says whether image, at fit, is held or being read.
  has(image: ToolImage, fit = 0): boolean {
    return this.#urls.has(key(image, fit));
  }

  url(image: ToolImage, fit = 0): Promise<string> {
    const k = key(image, fit);
    const had = this.#urls.get(k);
    if (had) {
      this.#urls.delete(k);
      this.#urls.set(k, had);
      return had;
    }
    const url = this.#client
      .readBlob(
        image.blob,
        fit
          ? { maxSize: image.size, variant: new TextEncoder().encode(String(fit)) }
          : { maxSize: image.size },
      )
      .then((b) => URL.createObjectURL(new Blob([b as BlobPart], { type: mediaType(b, image) })));
    url.catch(() => {
      if (this.#urls.get(k) === url) this.#urls.delete(k);
    });
    this.#urls.set(k, url);
    for (const [k, old] of this.#urls) {
      if (this.#urls.size <= kept) break;
      if (this.#shown.has(k)) continue;
      this.#urls.delete(k);
      old.then(URL.revokeObjectURL, () => {});
    }
    return url;
  }
}

const key = (image: ToolImage, fit: number) => (fit ? `${image.blob}\n${fit}` : image.blob);

// mediaType is the type of b, which a copy made to fit may have changed
// from the image's.
function mediaType(b: Uint8Array, image: ToolImage): string {
  if (b[0] === 0xff && b[1] === 0xd8) return "image/jpeg";
  if (b[0] === 0x89 && b[1] === 0x50) return "image/png";
  return image.mediaType;
}
