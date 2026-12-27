// A complete number of base64 groups in each slice, except the last.
// Yield to input and navigation instead of growing one binary string.
export async function encodeFile(data: Uint8Array, current: () => boolean = () => true) {
  const pieces: string[] = [];
  const size = 3 * 2048;
  let start = performance.now();
  for (let at = 0; at < data.length; at += size) {
    if (!current()) return;
    pieces.push(btoa(String.fromCharCode(...data.subarray(at, at + size))));
    if (performance.now() - start >= 3 && at + size < data.length) {
      await new Promise<void>((resolve) => setTimeout(resolve, 0));
      start = performance.now();
    }
  }
  return current() ? pieces.join("") : undefined;
}

// Native capture sends canonical Base64. Decode on complete four-character
// groups and yield between batches so a stopped camera cannot enqueue a frame.
export async function decodeFrame(encoded: string, current: () => boolean) {
  const data = new Uint8Array(Math.ceil(encoded.length / 4) * 3);
  let offset = 0;
  let start = performance.now();
  const size = 8192;
  for (let at = 0; at < encoded.length; at += size) {
    if (!current()) return;
    const batch = encoded.slice(at, at + size);
    if ((at + size < encoded.length && batch.includes("=")) || /\s/.test(batch))
      throw new Error("Invalid media frame.");
    const bin = atob(batch);
    for (let i = 0; i < bin.length; i++) data[offset++] = bin.charCodeAt(i);
    if (performance.now() - start >= 3 && at + size < encoded.length) {
      await new Promise<void>((resolve) => setTimeout(resolve, 0));
      start = performance.now();
    }
  }
  return current() ? data.subarray(0, offset) : undefined;
}
