import type { Remote } from "@bowl42/keywire/state";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { commandResult } from "./command.ts";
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
  client: Pick<Remote, "command">,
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
    await commandResult(client, "exit.offer", toBinary(CreateExitOfferSchema, offer)),
  );
}
// setExitGrantExpiry has grant id end at expiresMs; undefined, not until
// revoked. Its borrower keeps it.
export async function setExitGrantExpiry(
  client: Pick<Remote, "command">,
  id: Uint8Array,
  expiresMs: bigint | undefined,
) {
  const q = create(SetExitGrantExpirySchema, {
    id,
    expiresMs: expiresMs ?? 0n,
    noExpiry: expiresMs === undefined,
  });
  await commandResult(client, "exit.expiry", toBinary(SetExitGrantExpirySchema, q));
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
  client: Pick<Remote, "command">,
  code: string,
  dialAddresses: string[] = [],
) {
  const invitation = decodeExitOffer(code);
  if (dialAddresses.length === 0) {
    await commandResult(client, "exit.add", toBinary(AddExitSchema, invitation));
    return;
  }
  // Only the invitation comes from the lender's code; permissions live in
  // a separate request that even unknown invitation fields cannot populate.
  const request = create(RedeemExitSchema, { invitation, dialAddresses });
  await commandResult(client, "exit.redeem", toBinary(RedeemExitSchema, request));
}
export async function removeExit(client: Pick<Remote, "command">, id: string) {
  await commandResult(
    client,
    "exit.remove",
    toBinary(RemoveExitSchema, create(RemoveExitSchema, { id })),
  );
}
export async function revokeExitGrant(client: Pick<Remote, "command">, id: Uint8Array) {
  await commandResult(
    client,
    "exit.revoke",
    toBinary(RevokeExitGrantSchema, create(RevokeExitGrantSchema, { id })),
  );
}
export async function exitStatuses(client: Pick<Remote, "query">) {
  return fromBinary(ExitStatusesSchema, await client.query("exit.status", new Uint8Array())).exits;
}

export const EXIT_PARTICIPATION = "exit-participation";
export async function setExitParticipation(client: Pick<Remote, "command">, off: boolean) {
  await commandResult(
    client,
    "exit.participation.set",
    toBinary(SetExitParticipationSchema, create(SetExitParticipationSchema, { off })),
  );
}

export async function setExitEngineErrors(client: Pick<Remote, "command">, hide: boolean) {
  await commandResult(
    client,
    "exit.errors.set",
    toBinary(SetExitEngineErrorsSchema, create(SetExitEngineErrorsSchema, { hide })),
  );
}

export async function hostedExitEngines(client: Pick<Remote, "query">) {
  return fromBinary(EnginesSchema, await client.query("exit.host.engines", new Uint8Array()))
    .engines;
}
