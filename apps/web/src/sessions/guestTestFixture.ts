// Synthetic signed fixtures shared by the guest logic tests.
import { createHash, createPrivateKey, createPublicKey, sign } from "node:crypto";
import { create, toBinary } from "@bufbuild/protobuf";
import { DOMAIN, GrantSchema, ShareLevel, ShareLinkSchema } from "@vandra/app";

export const now = 1_900_000_000_000;
export const bytes = (value: number, length = 32) => new Uint8Array(length).fill(value);
const join = (...values: Uint8Array[]) => new Uint8Array(values.flatMap((value) => [...value]));
function variable(value: bigint): Uint8Array {
  const out: number[] = [];
  do {
    out.push(Number(value & 127n) | (value > 127n ? 128 : 0));
    value >>= 7n;
  } while (value);
  return Uint8Array.from(out);
}
const number = (field: number, value: bigint) => join(variable(BigInt(field * 8)), variable(value));
const field = (field: number, value: Uint8Array) =>
  join(variable(BigInt(field * 8 + 2)), variable(BigInt(value.length)), value);
const seed = bytes(1);
const key = createPrivateKey({
  key: Buffer.concat([Buffer.from("302e020100300506032b657004220420", "hex"), seed]),
  format: "der",
  type: "pkcs8",
});
const publicKey = new Uint8Array(
  createPublicKey(key).export({ format: "der", type: "spki" }).subarray(-32),
);
export const network = new Uint8Array(
  createHash("sha256")
    .update(join(new TextEncoder().encode(`${DOMAIN} network v1\0`), publicKey))
    .digest(),
);
const nodeKey = bytes(3);
const node = bytes(6, 16);
const envelope = (domain: string, payload: Uint8Array) =>
  join(
    Uint8Array.of(1),
    publicKey,
    sign(
      null,
      join(new TextEncoder().encode(`${domain}\0`), Uint8Array.of(1), network, payload),
      key,
    ),
    payload,
  );
export const genesis = envelope(
  `${DOMAIN} roster v1`,
  join(
    number(1, 3n),
    number(2, BigInt(now - 1000)),
    field(3, nodeKey),
    field(4, publicKey),
    field(6, new TextEncoder().encode("Synthetic Node")),
    field(8, node),
  ),
);
export function inviteFixture(expiresMs = BigInt(now + 60_000), grantExpiry = 0n) {
  const grant = create(GrantSchema, {
    session: "synthetic-session",
    title: "Shared conversation",
    sharer: "Avery",
    level: ShareLevel.VIEW,
    expiresMs: grantExpiry,
    scope: { kind: { case: "whole", value: {} } },
  });
  const payload = join(
    number(1, 1n),
    field(2, node),
    number(3, expiresMs),
    field(4, publicKey),
    field(5, bytes(9, 16)),
    field(7, toBinary(GrantSchema, grant)),
  );
  const invite = join(field(1, envelope(`${DOMAIN} token v1`, payload)), field(2, genesis));
  return create(ShareLinkSchema, {
    invite,
    inviteSeed: seed,
    reach: {
      network,
      nodeKey,
      endpoints: ["wss://node.example/ws"],
      relays: ["wss://relay.example/ws"],
    },
  });
}

export function shareFixture(grantee: Uint8Array, anonymous = false) {
  const grant = create(GrantSchema, {
    session: "synthetic-session",
    level: ShareLevel.MESSAGE,
    scope: { kind: { case: "whole", value: {} } },
  });
  const payload = join(
    number(1, 2n),
    field(2, node),
    field(5, bytes(9, 16)),
    field(6, grantee),
    field(7, toBinary(GrantSchema, grant)),
    ...(anonymous ? [number(8, 1n)] : []),
  );
  return join(field(1, envelope(`${DOMAIN} token v1`, payload)), field(2, genesis));
}
