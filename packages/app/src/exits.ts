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
  SetExitParticipationSchema,
} from "./gen/vandra/app/v1/exit_pb.ts";

export * from "./gen/vandra/app/v1/exit_pb.ts";
export const EXITS = "exits";
export const EXIT_GRANTS = "exit-grants";

export async function createExitOffer(
  client: Pick<Remote, "query">,
  entries: ExitEntry[],
  expiresMs: bigint,
  label: string,
) {
  return new TextDecoder().decode(
    await client.query(
      "exit.offer",
      toBinary(CreateExitOfferSchema, create(CreateExitOfferSchema, { entries, expiresMs, label })),
    ),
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
export async function exitEngines(client: Pick<Remote, "query">, id: string) {
  return fromBinary(
    EnginesSchema,
    await client.query(
      "exit.engines",
      toBinary(RemoveExitSchema, create(RemoveExitSchema, { id })),
    ),
  ).engines;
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

export async function hostedExitEngines(client: Pick<Remote, "query">) {
  return fromBinary(EnginesSchema, await client.query("exit.host.engines", new Uint8Array()))
    .engines;
}
