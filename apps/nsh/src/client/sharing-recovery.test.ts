import { create, toBinary } from "@bufbuild/protobuf";
import { Failure, Uncertain } from "@openvandra/keywire/state";
import {
  API,
  declared,
  decodeShareLink,
  ReachSchema,
  ShareInvitationSchema,
  ShareLevel,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { createBlackholeRemote, installFakeClock } from "./blackhole-remote.ts";
import { SharingClient } from "./sharing.ts";
import { COMMAND_TIMEOUT_MS } from "./timeout.ts";

function fixture() {
  const bh = createBlackholeRemote({
    allow: [declared(API.relayList).name, "share.revoke"],
    answer: async (name) => {
      if (name === "share.revoke") throw new Failure("not_found", "Already removed");
      return new Uint8Array();
    },
  });
  const sharing = new SharingClient();
  const attach = (node: string) =>
    sharing.attach(bh.remote, node, create(ReachSchema), `https://${node}.example`);
  attach("a");
  const start = () =>
    sharing
      .create("s", "Synthetic", [], {
        level: ShareLevel.VIEW,
        expiresMs: 0n,
        scope: { kind: "whole" },
        review: false,
      })
      .catch((e) => e);
  const success = {
    accepted: true,
    result: toBinary(
      ShareInvitationSchema,
      create(ShareInvitationSchema, { token: Uint8Array.of(42) }),
    ),
  };
  return { bh, sharing, attach, start, success };
}

test("switching away and back cannot repeat a share before or after the deadline", async () => {
  const clock = installFakeClock();
  const { bh, sharing, attach, start, success } = fixture();
  try {
    const making = start();
    await clock.advance(0);
    expect(bh.calls).toHaveLength(1);
    attach("b");
    expect(sharing.unconfirmed("s")).toBe(false);
    attach("a");
    const retry = start();
    await clock.advance(0);
    expect(bh.calls).toHaveLength(1);
    expect((await retry) instanceof Error).toBe(true);
    expect(sharing.unconfirmed("s")).toBe(true);
    await expect(sharing.checkCreated("s")).rejects.toThrow("still making");
    await clock.advance(COMMAND_TIMEOUT_MS);
    expect((await making) instanceof Uncertain).toBe(true);
    const after = start();
    await clock.advance(0);
    expect(bh.calls).toHaveLength(1);
    expect((await after) instanceof Error).toBe(true);
    await expect(sharing.checkCreated("s")).rejects.toThrow("unknown");
    expect(bh.outcomeQueries).toEqual([bh.calls[0]!.id]);
    attach("b");
    bh.calls[0]!.resolve(success);
    await clock.advance(0);
    expect(await sharing.checkCreated("s")).toBeUndefined();
    expect(sharing.snapshot.error).toBe("");
    attach("a");
    const link = await sharing.checkCreated("s");
    expect(link).toContain("https://a.example/#/share/");
    const invite = decodeShareLink(link!.split("#/share/")[1]!);
    expect([...invite.invite]).toEqual([42]);
    expect(invite.inviteSeed.length).toBeGreaterThan(0);
    expect(sharing.unconfirmed("s")).toBe(false);
  } finally {
    sharing.attach();
    clock.restore();
  }
});

test("an on-time share completed away from its Node is recoverable only there", async () => {
  const clock = installFakeClock();
  const { bh, sharing, attach, start, success } = fixture();
  try {
    const making = start();
    await clock.advance(0);
    attach("b");
    bh.calls[0]!.resolve(success);
    expect((await making) instanceof Error).toBe(true);
    expect(await sharing.checkCreated("s")).toBeUndefined();
    attach("a");
    expect(await sharing.checkCreated("s")).toContain("https://a.example/#/share/");
  } finally {
    sharing.attach();
    clock.restore();
  }
});

test("an unrelated missing share cannot discard the only copy of a pending invite key", async () => {
  const clock = installFakeClock();
  const { bh, sharing, start, success } = fixture();
  try {
    const making = start();
    await clock.advance(0);
    await clock.advance(COMMAND_TIMEOUT_MS);
    await making;
    await expect(sharing.revoke(Uint8Array.of(2))).rejects.toThrow("Already removed");
    expect(sharing.unconfirmed("s")).toBe(true);
    bh.calls[0]!.resolve(success);
    await clock.advance(0);
    expect(await sharing.checkCreated("s")).toContain("https://a.example/#/share/");
  } finally {
    sharing.attach();
    clock.restore();
  }
});

test("late share refusal stays on its own Node and access loss invalidates late success", async () => {
  const clock = installFakeClock();
  const { bh, sharing, attach, start, success } = fixture();
  try {
    const making = start();
    await clock.advance(0);
    await clock.advance(COMMAND_TIMEOUT_MS);
    await making;
    attach("b");
    bh.calls[0]!.reject(new Failure("forbidden", "Refused on A"));
    await clock.advance(0);
    expect(sharing.snapshot.error).toBe("");
    attach("a");
    expect(sharing.unconfirmed("s")).toBe(false);
    const again = start();
    await clock.advance(0);
    sharing.attach();
    attach("a");
    bh.calls[1]!.resolve(success);
    await again;
    expect(sharing.unconfirmed("s")).toBe(false);
  } finally {
    sharing.attach();
    clock.restore();
  }
});

test("a stale check cannot consume a link after switching away and back", async () => {
  const clock = installFakeClock();
  const { bh, sharing, attach, start, success } = fixture();
  try {
    const making = start();
    await clock.advance(0);
    await clock.advance(COMMAND_TIMEOUT_MS);
    await making;
    bh.hold("outcome");
    const checking = sharing.checkCreated("s").catch((e) => e);
    attach("b");
    attach("a");
    const accepted = {
      state: "accepted" as const,
      epoch: Uint8Array.of(1),
      digest: Uint8Array.of(2),
      result: success.result,
    };
    bh.calls.find((call) => call.kind === "outcome")!.resolve(accepted);
    await checking;
    expect(sharing.unconfirmed("s")).toBe(true);
    bh.allow("outcome");
    bh.setOutcome(bh.calls[0]!.id!, accepted);
    expect(await sharing.checkCreated("s")).toContain("https://a.example/#/share/");
  } finally {
    sharing.attach();
    clock.restore();
  }
});
