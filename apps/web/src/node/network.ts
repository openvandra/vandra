import type { Client } from "@openvandra/keywire";
import { deflate } from "@openvandra/keywire/compress";
import type { KeptDevice } from "@openvandra/keywire/nodekit";
import { type Remote, State } from "@openvandra/keywire/state";
import { blobLimits } from "./blobs.ts";

// APP names Vandra to keywire: a Node and its devices must agree on it.
export const APP = "vandra";

// PUBLIC_STUN are STUN servers anyone may ask, so that a device learns its
// address beyond its NAT even when no Relay answers STUN, as one behind a
// carrier NAT.
const PUBLIC_STUN = ["stun.cloudflare.com:3478"];

// Network is this device's connection to its Network's Nodes: one keywire
// Client and the state client that reaches each Node over it.
export interface Network {
  readonly client: Client;
  readonly state: State;
  // remote is the state client of the Node whose key is key.
  remote(key: Uint8Array): Remote;
  close(): Promise<void>;
}

// openNetwork connects device to its Network. Vandra keeps no shared
// collections: everything is a Node's own, read through its Remote. The
// deflate codec lets a Node compress what it declares so (transcripts and
// the large collections); a Node without it answers uncompressed.
export async function openNetwork(
  device: KeptDevice,
  opts: { onError?: (error: unknown) => void } = {},
): Promise<Network> {
  const state = await State.open({ collections: [], limits: blobLimits });
  const client = device.client({
    app: APP,
    extensions: [state.extension()],
    stun: PUBLIC_STUN,
    compression: deflate,
    ...(opts.onError && { onError: opts.onError }),
  });
  return {
    client,
    state,
    remote: (key) => state.node(key),
    async close() {
      client.close();
      await state.close();
    },
  };
}
