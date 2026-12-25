import { readFileSync } from "node:fs";
import { setTimeout as delay } from "node:timers/promises";
import { Client, dialGuest, importKeypair, Roster } from "@openvandra/keywire";
import { defaultStateLimits, MAX_BLOB_CHUNKS, State } from "@openvandra/keywire/state";
import { DOMAIN } from "./domain.ts";

const input = JSON.parse(readFileSync(0, "utf8"));
const bytes = (value: string) => new Uint8Array(Buffer.from(value, "base64"));
const network = bytes(input.network);
const remote = bytes(input.remote);
const keypair = await importKeypair(bytes(input.key), bytes(input.public));
const options = { app: "vandra", domain: DOMAIN, network, keypair };
const maxBlob = MAX_BLOB_CHUNKS * defaultStateLimits.chunkSize;
const state = await State.open(
  input.share ? { collections: [] } : { collections: [], limits: { maxBlob } },
);
let client: Client | undefined;
try {
  if (!input.share) {
    client = new Client({
      ...options,
      roster: Roster.open(network, input.records.map(bytes), Date.now(), DOMAIN),
      events: null,
      extensions: [state.extension()],
    });
    await state.ready();
  }
  const node = input.share
    ? state.guest(() =>
        dialGuest(input.url, { ...options, remote, anonymous: true, share: bytes(input.share) }),
      )
    : state.node(remote);
  const deadline = Date.now() + 5000;
  while (node.state !== "connected") {
    if (Date.now() >= deadline) throw new Error(`Remote stayed ${node.state}`);
    await delay(10);
  }
  if ((node.info()?.frameBound ?? Infinity) > 564579) throw new Error("unexpected frame bound");
} finally {
  client?.close();
  await state.close();
}
