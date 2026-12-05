import type { Remote } from "@bowl42/keywire/state";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { EnginesSchema } from "./gen/vandra/app/v1/bridge_pb.ts";
import {
  AddExitSchema,
  CreateExitOfferSchema,
  type ExitEntry,
  ExitStatusesSchema,
  RedeemExitSchema,
  RemoveExitSchema,
  RevokeExitGrantSchema,
  SetExitEngineErrorsSchema,
  SetExitGrantExpirySchema,
  SetExitParticipationSchema,
} from "./gen/vandra/app/v1/exit_pb.ts";

export * from "./gen/vandra/app/v1/exit_pb.ts";
export const EXITS = "exits";
export const EXIT_GRANTS = "exit-grants";
// EXIT_ENGINES holds what each Exit lends, as the Network last listed it.
export const EXIT_ENGINES = "exit-engines";

// EXIT_NO_EXPIRY is a grant's expiresMs when the lender chose no end.
export const EXIT_NO_EXPIRY = 9223372036854775807n;

// createExitOffer offers entries until expiresMs; undefined, until revoked.
export async function createExitOffer(
  client: Pick<Remote, "query">,
  entries: ExitEntry[],
  expiresMs: bigint | undefined,
  label: string,
) {
  const offer = create(CreateExitOfferSchema, {
    entries,
    expiresMs: expiresMs ?? 0n,
    noExpiry: expiresMs === undefined,
    label,
  });
  return new TextDecoder().decode(
    await client.query("exit.offer", toBinary(CreateExitOfferSchema, offer)),
  );
}
// setExitGrantExpiry has grant id end at expiresMs; undefined, not until
// revoked. Its borrower keeps it.
export async function setExitGrantExpiry(
  client: Pick<Remote, "query">,
  id: Uint8Array,
  expiresMs: bigint | undefined,
) {
  const q = create(SetExitGrantExpirySchema, {
    id,
    expiresMs: expiresMs ?? 0n,
    noExpiry: expiresMs === undefined,
  });
  await client.query("exit.expiry", toBinary(SetExitGrantExpirySchema, q));
}
export function decodeExitOffer(code: string) {
  const value = code.trim().replace(/^vandra-exit:/, "");
  if (!value || value.length > 32768 || !/^[\w-]+$/.test(value))
    throw new Error("Invalid Exit offer");
  return fromBinary(
    AddExitSchema,
    Uint8Array.from(atob(value.replaceAll("-", "+").replaceAll("_", "/")), (c) => c.charCodeAt(0)),
  );
}
export async function addExit(
  client: Pick<Remote, "query">,
  code: string,
  dialAddresses: string[] = [],
) {
  const invitation = decodeExitOffer(code);
  if (dialAddresses.length === 0) {
    await client.query("exit.add", toBinary(AddExitSchema, invitation));
    return;
  }
  // Only the invitation comes from the lender's code; permissions live in
  // a separate request that even unknown invitation fields cannot populate.
  const request = create(RedeemExitSchema, { invitation, dialAddresses });
  await client.query("exit.redeem", toBinary(RedeemExitSchema, request));
}
export async function removeExit(client: Pick<Remote, "query">, id: string) {
  await client.query("exit.remove", toBinary(RemoveExitSchema, create(RemoveExitSchema, { id })));
}
export async function revokeExitGrant(client: Pick<Remote, "query">, id: Uint8Array) {
  await client.query(
    "exit.revoke",
    toBinary(RevokeExitGrantSchema, create(RevokeExitGrantSchema, { id })),
  );
}
export async function exitStatuses(client: Pick<Remote, "query">) {
  return fromBinary(ExitStatusesSchema, await client.query("exit.status", new Uint8Array())).exits;
}

export const EXIT_PARTICIPATION = "exit-participation";
export async function setExitParticipation(client: Pick<Remote, "query">, off: boolean) {
  await client.query(
    "exit.participation.set",
    toBinary(SetExitParticipationSchema, create(SetExitParticipationSchema, { off })),
  );
}

export async function setExitEngineErrors(client: Pick<Remote, "query">, hide: boolean) {
  await client.query(
    "exit.errors.set",
    toBinary(SetExitEngineErrorsSchema, create(SetExitEngineErrorsSchema, { hide })),
  );
}

export async function hostedExitEngines(client: Pick<Remote, "query">) {
  return fromBinary(EnginesSchema, await client.query("exit.host.engines", new Uint8Array()))
    .engines;
}
