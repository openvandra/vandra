import { type BlobRead, Failure, type ReadBlobOptions } from "@openvandra/keywire/state";

// BlobReads reads blobs as streams, as a Remote does.
export interface BlobReads {
  readBlob(name: string, opts?: ReadBlobOptions): Promise<BlobRead>;
}

// FileSink takes a file's bytes in order, then closes, or is aborted.
export interface FileSink {
  write(chunk: Uint8Array): Promise<void>;
  close(): Promise<void>;
  abort(): Promise<void>;
}

// tries bounds the reads in a row that fail before any chunk comes.
const tries = 3;

// maxPrepares bounds the prepares of one download.
const maxPrepares = 3;

// final are the failures another read would meet again.
const final = new Set([
  "not_found",
  "forbidden",
  "too_large",
  "changed",
  "digest",
  "corrupt",
  "gone",
  "unprepared",
]);

// SinkFailed is the destination failing, as a full disk does: reading
// again would meet it again.
class SinkFailed extends Error {
  constructor(override readonly cause: unknown) {
    super("the file could not be written");
  }
}

async function toSink(p: Promise<void>): Promise<void> {
  try {
    await p;
  } catch (e) {
    throw new SinkFailed(e);
  }
}

// download reads the blob name, of size bytes, into sink chunk by chunk,
// each verified, holding no more of it than the chunk in hand. A read cut
// off is taken up again where its last chunk ended; progress is told the
// bytes written. A blob the Node is yet to prepare is prepared, then
// read again: whether it is prepared, only a read tells. It is prepared
// at most maxPrepares times, then fails as "failed", to be asked again.
export async function download(
  client: BlobReads,
  name: string,
  size: number,
  sink: FileSink,
  progress: (written: number) => void,
  signal?: AbortSignal,
  prepare?: () => Promise<unknown>,
): Promise<void> {
  let prepared = 0;
  let written = 0;
  let digest: Uint8Array | undefined;
  let failed = 0;
  try {
    for (;;) {
      signal?.throwIfAborted();
      try {
        const read = await client.readBlob(name, {
          maxSize: Math.max(size, 1),
          ...(digest ? { from: { offset: written, digest } } : {}),
        });
        digest = read.digest;
        const reader = read.stream.getReader();
        const stop = () => void reader.cancel().catch(() => {});
        signal?.addEventListener("abort", stop, { once: true });
        let ended = false;
        try {
          for (;;) {
            const { done, value } = await reader.read();
            if (done) break;
            signal?.throwIfAborted();
            await toSink(sink.write(value));
            written += value.length;
            failed = 0;
            progress(written);
          }
          ended = true;
        } finally {
          signal?.removeEventListener("abort", stop);
          // A read left unfinished is let go of, not left holding the Node.
          if (!ended) stop();
        }
        signal?.throwIfAborted();
        await toSink(sink.close());
        return;
      } catch (e) {
        if (e instanceof SinkFailed) throw e.cause;
        if (prepare && e instanceof Failure && e.code === "unprepared") {
          if (++prepared > maxPrepares)
            throw new Failure("failed", "the file could not be prepared");
          await prepare();
          continue;
        }
        if (signal?.aborted || (e instanceof Failure && final.has(e.code)) || ++failed >= tries)
          throw e;
      }
    }
  } catch (e) {
    await sink.abort().catch(() => {});
    throw e;
  }
}
