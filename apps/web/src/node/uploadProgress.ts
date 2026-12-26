import type { BlobStreamSource } from "@openvandra/keywire/state";

// piece bounds what the source gives at once: keywire takes no piece past
// its chunk size, at least 64 KiB, and a browser reads a file in pieces
// of its own choosing, larger at times.
const piece = 64 << 10;

// withProgress is file as keywire reads it to write it, a slice at a
// time, telling progress how far it is: null while it is hashed, as its
// first read is, then the share of it read to be sent, from where the
// Node's copy left off.
export function withProgress(
  file: Blob,
  progress: (share: number | null) => void,
): BlobStreamSource {
  let opened = 0;
  const share = (at: number) => (file.size === 0 ? 1 : at / file.size);
  return {
    size: file.size,
    open(offset) {
      const sending = opened++ > 0;
      progress(sending ? share(offset) : null);
      let at = offset;
      return file
        .slice(offset)
        .stream()
        .pipeThrough(
          new TransformStream<Uint8Array, Uint8Array>({
            transform(chunk, out) {
              for (let i = 0; i < chunk.length; i += piece)
                out.enqueue(chunk.subarray(i, i + piece));
              at += chunk.length;
              if (sending) progress(share(at));
            },
          }),
        );
    },
  };
}
