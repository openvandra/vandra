import { create, fromBinary, type MessageInitShape, toBinary } from "@bufbuild/protobuf";
import { ed25519 } from "@noble/curves/ed25519.js";
import type { Remote } from "@openvandra/keywire/state";
import { commandResult } from "./command.ts";
import {
  AddSharedSchema,
  AnswerRequestSchema,
  AuditEventSchema,
  CreateInviteSchema,
  type Reach,
  RemoveSharedSchema,
  ReviewSchema,
  RevokeShareSchema,
  type Shared,
  SharedSchema,
  ShareInvitationSchema,
  ShareSchema,
} from "./gen/vandra/app/v1/app_pb.ts";

export const SHARED = "shared";
export const decodeShared = (data: Uint8Array): Shared => fromBinary(SharedSchema, data);
export async function addShared(
  client: Pick<Remote, "command">,
  share: Uint8Array,
  reach: Reach,
): Promise<void> {
  await commandResult(
    client,
    "share.join",
    toBinary(AddSharedSchema, create(AddSharedSchema, { share, reach })),
  );
}
export async function removeShared(client: Pick<Remote, "command">, id: Uint8Array): Promise<void> {
  await commandResult(
    client,
    "share.leave",
    toBinary(RemoveSharedSchema, create(RemoveSharedSchema, { id })),
  );
}

export const SHARES = "shares";
export const REVIEWS = "reviews";
export const AUDIT = "audit";
export const decodeShare = (data: Uint8Array) => fromBinary(ShareSchema, data);
export const decodeReview = (data: Uint8Array) => fromBinary(ReviewSchema, data);
export const decodeAuditEvent = (data: Uint8Array) => fromBinary(AuditEventSchema, data);

export async function shareInvite(
  client: Pick<Remote, "command">,
  invite: MessageInitShape<typeof CreateInviteSchema>,
) {
  return fromBinary(
    ShareInvitationSchema,
    await commandResult(
      client,
      "share.invite",
      toBinary(CreateInviteSchema, create(CreateInviteSchema, invite)),
    ),
  ).token;
}
export async function revokeShare(client: Pick<Remote, "command">, id: Uint8Array): Promise<void> {
  await commandResult(
    client,
    "share.revoke",
    toBinary(RevokeShareSchema, create(RevokeShareSchema, { id })),
  );
}

export function answerReview(client: Pick<Remote, "command">, id: string, allow: boolean) {
  return client.command(
    "request.answer",
    toBinary(AnswerRequestSchema, create(AnswerRequestSchema, { requestId: id, allow })),
  );
}

export function generateInviteKey(): { seed: Uint8Array; publicKey: Uint8Array } {
  const seed = crypto.getRandomValues(new Uint8Array(32));
  return { seed, publicKey: ed25519.getPublicKey(seed) };
}
