import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";
import { createExitOffer, decodeExitOffer } from "./exits.ts";
import {
  CreateExitOfferSchema,
  ExitEntrySchema,
  ExitOfferSchema,
} from "./gen/vandra/app/v1/exit_pb.ts";

describe("Exit offers", () => {
  it("carries the one-use invitation key without a caller identity", async () => {
    const offer = create(ExitOfferSchema, {
      invite: new Uint8Array([1, 2, 3]),
      network: new Uint8Array(32),
      hostKey: new Uint8Array(32),
      name: "Synthetic Exit",
    });
    let publicKey: Uint8Array = new Uint8Array();
    const code = await createExitOffer(
      {
        query: async (name, args) => {
          expect(name).toBe("exit.offer");
          const q = fromBinary(CreateExitOfferSchema, args!);
          expect(q.entries).toHaveLength(1);
          publicKey = q.inviteKey;
          return toBinary(ExitOfferSchema, offer);
        },
      },
      [create(ExitEntrySchema, { agent: "synthetic" })],
      100n,
      "Alice",
    );
    const parsed = decodeExitOffer(code);
    expect(parsed.offer).toEqual(offer);
    expect(parsed.invitePrivate).toHaveLength(64);
    expect(parsed.invitePrivate.slice(32)).toEqual(publicKey);
  });
  it.each(["", "vandra-exit:", "!bad", "a".repeat(32769)])(
    "refuses malformed or oversized codes",
    (code) => {
      expect(() => decodeExitOffer(code)).toThrow();
    },
  );
});
