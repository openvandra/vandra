import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";
import { addExit, createExitOffer, decodeExitOffer } from "./exits.ts";
import {
  AddExitSchema,
  CreateExitOfferSchema,
  ExitEntrySchema,
  ExitOfferCodeSchema,
  ExitOfferSchema,
  RedeemExitSchema,
} from "./gen/vandra/app/v1/exit_pb.ts";

describe("Exit offers", () => {
  it("preserves the isolated host’s offer and invitation key", async () => {
    const offer = create(ExitOfferSchema, {
      invite: new Uint8Array([1, 2, 3]),
      network: new Uint8Array(32),
      hostKey: new Uint8Array(32),
      name: "Synthetic Exit",
    });
    const invitation = create(AddExitSchema, { offer, invitePrivate: new Uint8Array(64).fill(7) });
    const hostCode = `vandra-exit:${btoa(
      String.fromCharCode(...toBinary(AddExitSchema, invitation)),
    )
      .replaceAll("+", "-")
      .replaceAll("/", "_")
      .replace(/=+$/, "")}`;
    const code = await createExitOffer(
      {
        command: async (name, args) => {
          expect(name).toBe("exit.offer");
          const q = fromBinary(CreateExitOfferSchema, args!);
          expect(q.entries).toHaveLength(1);
          expect(q.label).toBe("Alice");
          expect(q.expiresMs).toBe(100n);
          return {
            accepted: true,
            result: toBinary(ExitOfferCodeSchema, create(ExitOfferCodeSchema, { code: hostCode })),
          };
        },
      },
      [create(ExitEntrySchema, { agent: "synthetic" })],
      100n,
      "Alice",
    );
    const parsed = decodeExitOffer(code);
    expect(parsed.offer).toEqual(offer);
    expect(parsed.invitePrivate).toHaveLength(64);
    expect(parsed.invitePrivate).toEqual(invitation.invitePrivate);
    expect(code).toBe(hostCode);
  });
  it("round trips an offer containing the legacy address bound", () => {
    const relays = Array.from({ length: 16 }, (_, i) => {
      const base = `wss://relay-${i}.example/`;
      return base + "a".repeat(128 - base.length);
    });
    const invitation = create(AddExitSchema, { offer: create(ExitOfferSchema, { relays }) });
    const code = btoa(String.fromCharCode(...toBinary(AddExitSchema, invitation)))
      .replaceAll("+", "-")
      .replaceAll("/", "_")
      .replace(/=+$/, "");
    expect(code.length).toBeLessThan(32768);
    expect(decodeExitOffer(code).offer?.relays).toEqual(relays);
  });
  it.each(["", "vandra-exit:", "!bad", "a".repeat(32769)])(
    "refuses malformed or oversized codes",
    (code) => {
      expect(() => decodeExitOffer(code)).toThrow();
    },
  );
  it("uses only separately entered dial exceptions, never the lender's code", async () => {
    const untrusted = new TextEncoder().encode("127.0.0.1:80");
    // Simulate an old client preserving a lender's unknown field 3.
    const raw = new Uint8Array([0x1a, untrusted.length, ...untrusted]);
    const code = btoa(String.fromCharCode(...raw))
      .replaceAll("+", "-")
      .replaceAll("/", "_")
      .replace(/=+$/, "");
    expect(toBinary(AddExitSchema, decodeExitOffer(code))).toEqual(raw);
    const sent: { route: string; allowed: string[] }[] = [];
    const client = {
      command: async (route: string, args?: Uint8Array) => {
        sent.push({
          route,
          allowed: fromBinary(RedeemExitSchema, args!).dialAddresses,
        });
        return { accepted: true as const, result: new Uint8Array() };
      },
    };
    await addExit(client, code);
    await addExit(client, code, ["192.168.1.10:7879"]);
    expect(sent).toEqual([
      { route: "exit.add", allowed: [] },
      { route: "exit.add", allowed: ["192.168.1.10:7879"] },
    ]);
  });
});
