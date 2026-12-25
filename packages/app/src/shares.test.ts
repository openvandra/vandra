import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { ed25519 } from "@noble/curves/ed25519.js";
import type { CommandOutcome, Remote } from "@openvandra/keywire/state";
import { expect, test } from "vitest";
import {
  AnswerRequestSchema,
  CreateInviteSchema,
  RevokeShareSchema,
  ShareInvitationSchema,
  ShareLevel,
} from "./gen/vandra/app/v1/app_pb.ts";
import { answerReview, generateInviteKey, revokeShare, shareInvite } from "./shares.ts";

test("invite keys have an independent seed and its Ed25519 public key", () => {
  const key = generateInviteKey();
  expect(key.seed).toHaveLength(32);
  expect(key.publicKey).toEqual(ed25519.getPublicKey(key.seed));
  expect(generateInviteKey().seed).not.toEqual(key.seed);
});

test("sharing helpers carry typed payloads and keep Node outcomes and failures", async () => {
  const calls: [string, Uint8Array][] = [];
  const outcome: CommandOutcome = { accepted: false, code: "not_found", message: "review ended" };
  const client = {
    command: async (name: string, data: Uint8Array): Promise<CommandOutcome> => {
      calls.push([name, data]);
      if (name === "request.answer") return outcome;
      if (name === "share.invite") {
        return {
          accepted: true,
          result: toBinary(
            ShareInvitationSchema,
            create(ShareInvitationSchema, { token: Uint8Array.of(9) }),
          ),
        };
      }
      return { accepted: true, result: new Uint8Array() };
    },
  } as unknown as Remote;
  expect(
    await shareInvite(client, {
      session: "s",
      inviteKey: new Uint8Array(32),
      level: ShareLevel.MESSAGE,
      scope: { case: "whole", value: {} },
    }),
  ).toEqual(Uint8Array.of(9));
  await revokeShare(client, Uint8Array.of(1));
  expect(await answerReview(client, "review", false)).toBe(outcome);
  expect(calls.map((c) => c[0])).toEqual(["share.invite", "share.revoke", "request.answer"]);
  expect(fromBinary(CreateInviteSchema, calls[0]![1])).toMatchObject({
    session: "s",
    level: ShareLevel.MESSAGE,
  });
  expect(fromBinary(RevokeShareSchema, calls[1]![1]).id).toEqual(Uint8Array.of(1));
  expect(fromBinary(AnswerRequestSchema, calls[2]![1])).toMatchObject({
    requestId: "review",
    allow: false,
  });
  await expect(
    revokeShare(
      {
        command: async () => {
          throw new Error("offline");
        },
      } as unknown as Remote,
      Uint8Array.of(1),
    ),
  ).rejects.toThrow("offline");
});
