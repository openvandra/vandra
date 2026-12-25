import {
  defaultStateLimits,
  MAX_BLOB_CHUNKS,
  type ReadBlobOptions,
  type Remote,
} from "@openvandra/keywire/state";

// blobLimits let a read take a blob as large as the protocol carries, as
// the Node does: a file an agent shows has no bound of its own.
export const blobLimits = { maxBlob: MAX_BLOB_CHUNKS * defaultStateLimits.chunkSize };

// WholeBlobs reads a blob whole: Vandra's are small enough to hold.
export interface WholeBlobs {
  readBlob(name: string, opts?: ReadBlobOptions): Promise<Uint8Array>;
}

export function wholeBlobs(client: Pick<Remote, "readBlob">): WholeBlobs {
  return {
    async readBlob(name, opts) {
      const read = await client.readBlob(name, opts);
      return new Uint8Array(await new Response(read.stream).arrayBuffer());
    },
  };
}
