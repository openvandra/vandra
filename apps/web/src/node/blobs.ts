import type { ReadBlobOptions, Remote } from "@bowl42/keywire/state";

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
