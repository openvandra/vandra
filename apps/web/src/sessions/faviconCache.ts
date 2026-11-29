import type { WholeBlobs } from "../node/blobs.ts";

// kept bounds the sites whose icons are held; maxIcon, one icon read, as
// the Node bounds it; retry is how long a site without one is not asked
// again.
const kept = 256;
const maxIcon = 256 << 10;
const retry = 5 * 60 * 1000;

// FaviconCache holds the icons of the sites conversations link to, as the
// Node reads and keeps them, for every view of its conversations: each
// site is asked once.
export class FaviconCache {
  readonly #client: WholeBlobs;
  readonly #icons = new Map<string, Promise<string | undefined>>();

  constructor(client: WholeBlobs) {
    this.#client = client;
  }

  // icon is host's icon as a source an img shows; none where it has none
  // or it could not be read.
  icon(host: string): Promise<string | undefined> {
    const had = this.#icons.get(host);
    this.#icons.delete(host);
    if (had) {
      this.#icons.set(host, had);
      return had;
    }
    const icon: Promise<string | undefined> = this.#client
      .readBlob(`favicon/${host}`, { maxSize: maxIcon })
      .then(
        (bytes) => {
          const type = iconType(bytes);
          return type ? `data:${type};base64,${base64(bytes)}` : undefined;
        },
        () => {
          // None: asked again a while later, not on every render.
          setTimeout(() => {
            if (this.#icons.get(host) === icon) this.#icons.delete(host);
          }, retry);
          return undefined;
        },
      );
    this.#icons.set(host, icon);
    for (const old of this.#icons.keys()) {
      if (this.#icons.size <= kept) break;
      this.#icons.delete(old);
    }
    return icon;
  }
}

// iconType is the media type of an icon's bytes: the pictures the Node
// serves, never SVG.
function iconType(b: Uint8Array): string | undefined {
  const starts = (...sig: number[]) => sig.every((v, i) => b[i] === v);
  if (starts(0x89, 0x50, 0x4e, 0x47)) return "image/png";
  if (starts(0xff, 0xd8, 0xff)) return "image/jpeg";
  if (starts(0x47, 0x49, 0x46, 0x38)) return "image/gif";
  if (starts(0x52, 0x49, 0x46, 0x46) && String.fromCharCode(...b.subarray(8, 12)) === "WEBP")
    return "image/webp";
  if (starts(0, 0, 1, 0)) return "image/x-icon";
  return undefined;
}

function base64(b: Uint8Array): string {
  let s = "";
  for (let i = 0; i < b.length; i += 0x8000) s += String.fromCharCode(...b.subarray(i, i + 0x8000));
  return btoa(s);
}
