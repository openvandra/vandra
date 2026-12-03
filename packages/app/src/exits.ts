import type { Remote } from "@bowl42/keywire/state";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { EnginesSchema } from "./gen/vandra/app/v1/bridge_pb.ts";
import {
  AddExitSchema,
  CreateExitOfferSchema,
  type ExitEntry,
  ExitOfferSchema,
  ExitStatusesSchema,
  RemoveExitSchema,
  RevokeExitGrantSchema,
  SetExitParticipationSchema,
} from "./gen/vandra/app/v1/exit_pb.ts";
import { generateInviteKey } from "./shares.ts";

export * from "./gen/vandra/app/v1/exit_pb.ts";
export const EXITS = "exits";
export const EXIT_GRANTS = "exit-grants";

export async function createExitOffer(
  client: Pick<Remote, "query">,
  entries: ExitEntry[],
  expiresMs: bigint,
  label: string,
) {
  const key = generateInviteKey();
  const offer = fromBinary(
    ExitOfferSchema,
    await client.query(
      "exit.offer",
      toBinary(
        CreateExitOfferSchema,
        create(CreateExitOfferSchema, { entries, expiresMs, label, inviteKey: key.publicKey }),
      ),
    ),
  );
  const privateKey = new Uint8Array(64);
  privateKey.set(key.seed);
  privateKey.set(key.publicKey, 32);
  const data = toBinary(AddExitSchema, create(AddExitSchema, { offer, invitePrivate: privateKey }));
  return `vandra-exit:${btoa(String.fromCharCode(...data))
    .replaceAll("+", "-")
    .replaceAll("/", "_")
    .replace(/=+$/, "")}`;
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
export async function addExit(client: Pick<Remote, "query">, code: string) {
  await client.query("exit.add", toBinary(AddExitSchema, decodeExitOffer(code)));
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
