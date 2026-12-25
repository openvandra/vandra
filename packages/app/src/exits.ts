import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { API, declared } from "./api.ts";
import { commandResult } from "./command.ts";
import { EnginesSchema } from "./gen/vandra/app/v1/bridge_pb.ts";
import {
  AddExitSchema,
  CreateExitOfferSchema,
  type ExitEntry,
  ExitOfferCodeSchema,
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
  return fromBinary(
    ExitOfferCodeSchema,
    await commandResult(
      client,
      declared(API.exitOffer).name,
      toBinary(CreateExitOfferSchema, offer),
    ),
  ).code;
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
  await commandResult(
    client,
    declared(API.exitSetExpiry).name,
    toBinary(SetExitGrantExpirySchema, q),
  );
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
  // Only the invitation comes from the lender's code; permissions live in
  // a separate field that even unknown invitation fields cannot populate.
  const request = create(RedeemExitSchema, { invitation, dialAddresses });
  await commandResult(client, declared(API.exitAdd).name, toBinary(RedeemExitSchema, request));
}
export async function removeExit(client: Pick<Remote, "command">, id: string) {
  await commandResult(
    client,
    declared(API.exitRemove).name,
    toBinary(RemoveExitSchema, create(RemoveExitSchema, { id })),
  );
}
export async function revokeExitGrant(client: Pick<Remote, "command">, id: Uint8Array) {
  await commandResult(
    client,
    declared(API.exitRevoke).name,
    toBinary(RevokeExitGrantSchema, create(RevokeExitGrantSchema, { id })),
  );
}
export async function exitStatuses(client: Pick<Remote, "query">) {
  return fromBinary(
    ExitStatusesSchema,
    await client.query(declared(API.exitStatus).name, new Uint8Array()),
  ).exits;
}

export const EXIT_PARTICIPATION = "exit-participation";
export async function setExitParticipation(client: Pick<Remote, "command">, off: boolean) {
  await commandResult(
    client,
    declared(API.exitSetParticipation).name,
    toBinary(SetExitParticipationSchema, create(SetExitParticipationSchema, { off })),
  );
}

export async function setExitEngineErrors(client: Pick<Remote, "command">, hide: boolean) {
  await commandResult(
    client,
    declared(API.exitSetErrors).name,
    toBinary(SetExitEngineErrorsSchema, create(SetExitEngineErrorsSchema, { hide })),
  );
}

export async function hostedExitEngines(client: Pick<Remote, "query">) {
  return fromBinary(
    EnginesSchema,
    await client.query(declared(API.exitHostEngines).name, new Uint8Array()),
  ).engines;
}
