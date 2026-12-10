import type { Remote } from "@bowl42/keywire/state";
import { create, fromBinary } from "@bufbuild/protobuf";
import {
  encodeShareLink,
  GuestSchema,
  ReachSchema,
  RequestSchema,
  SendMessageSchema,
  ShareCommandSchema,
  ShareLevel,
} from "@vandra/app";
import { expect, test, vi } from "vitest";
import {
  canAnswerGuest,
  canStopGuest,
  guestActions,
  guestCommands,
  guestPaths,
  guestQueries,
  ownsGuest,
  verifiedInvite,
  wrapShareCommand,
} from "./guestModel.ts";
import { bytes, inviteFixture, now } from "./guestTestFixture.ts";

test("verified invite binds the displayed grant to the signed Node and refuses expiry", () => {
  const link = inviteFixture();
  expect(verifiedInvite(encodeShareLink(link), now).grant.title).toBe("Shared conversation");
  link.reach!.nodeKey = bytes(4);
  expect(() => verifiedInvite(encodeShareLink(link), now)).toThrow();
  expect(() => verifiedInvite(encodeShareLink(inviteFixture(BigInt(now))), now)).toThrow();
  expect(() =>
    verifiedInvite(encodeShareLink(inviteFixture(BigInt(now + 60000), BigInt(now))), now),
  ).toThrow();
  expect(() => verifiedInvite("a".repeat(40_000), now)).toThrow();
});

test("each level grants exactly the protocol actions, including ownership and request type", () => {
  const expected = [
    {
      view: true,
      send: false,
      queue: false,
      editQueue: false,
      stop: false,
      answer: false,
      manage: false,
    },
    {
      view: true,
      send: true,
      queue: true,
      editQueue: "own",
      stop: "own",
      answer: "ownQuestions",
      manage: false,
    },
    {
      view: true,
      send: true,
      queue: true,
      editQueue: "own",
      stop: "all",
      answer: "all",
      manage: false,
    },
    {
      view: true,
      send: true,
      queue: true,
      editQueue: "all",
      stop: "all",
      answer: "all",
      manage: true,
    },
  ];
  for (const [i, level] of [
    ShareLevel.VIEW,
    ShareLevel.MESSAGE,
    ShareLevel.APPROVE,
    ShareLevel.MANAGE,
  ].entries()) {
    expect(guestActions(level)).toEqual(expected[i]);
    for (const own of [false, true]) {
      expect(canStopGuest(level, own)).toBe(
        level >= ShareLevel.APPROVE || (level === ShareLevel.MESSAGE && own),
      );
      for (const kind of ["questions", "permission"] as const) {
        const request = create(RequestSchema, {
          kind:
            kind === "questions"
              ? { case: "questions", value: {} }
              : { case: "permission", value: {} },
        });
        expect(canAnswerGuest(level, request, own)).toBe(
          level >= ShareLevel.APPROVE ||
            (level === ShareLevel.MESSAGE && own && kind === "questions"),
        );
      }
      const start = create(RequestSchema, { kind: { case: "start", value: {} } });
      expect(canAnswerGuest(level, start, own)).toBe(false);
    }
  }
  expect(guestActions(ShareLevel.UNSPECIFIED).view).toBe(false);
  const guest = create(GuestSchema, { share: bytes(1, 16), network: bytes(2), device: bytes(3) });
  expect(ownsGuest(guest, bytes(1, 16), bytes(2), bytes(3))).toBe(true);
  expect(ownsGuest(guest, bytes(1, 16), bytes(2), bytes(4))).toBe(false);
});

test("paths prefer direct before relays and leave out what is no WebSocket", () => {
  const reach = create(ReachSchema, {
    endpoints: [
      "ws://lan.example/ws",
      "wss://node.example/ws",
      "wss://node.example/ws",
      "https://bad.example",
    ],
    relays: ["wss://relay.example/ws"],
  });
  expect(guestPaths(reach)).toEqual([
    { kind: "direct", url: "ws://lan.example/ws" },
    { kind: "direct", url: "wss://node.example/ws" },
    { kind: "relay", url: "wss://relay.example/ws" },
  ]);
});

test("guest commands preserve the inner payload, constrain names, and use the share namespace", async () => {
  const command = vi.fn().mockResolvedValue({ accepted: true });
  const query = vi.fn().mockResolvedValue(new Uint8Array());
  const writeBlob = vi.fn().mockResolvedValue("uploaded");
  const client = { command, query, writeBlob } as unknown as Remote;
  const id = bytes(9, 16);
  const commands = guestCommands(client, id, ShareLevel.MESSAGE);
  await commands.send("ignored-session", "Hello");
  const [name, payload] = command.mock.calls[0]!;
  expect(name).toBe("share.send");
  const wrapped = fromBinary(ShareCommandSchema, payload);
  expect(wrapped.share).toEqual(id);
  expect(fromBinary(SendMessageSchema, wrapped.command).text).toBe("Hello");
  expect(await commands.rename("ignored", "Denied")).toMatchObject({ accepted: false });
  expect(await commands.forkSession("new", "old", "at")).toMatchObject({ accepted: false });
  await commands.upload(new Blob([bytes(1)]));
  expect(writeBlob.mock.calls[0]![0]).toBe(`share/${"09".repeat(16)}/upload`);
  const view = guestCommands(client, id, ShareLevel.VIEW);
  expect(await view.send("ignored", "Denied")).toMatchObject({ accepted: false });
  await expect(view.upload(new Blob([bytes(1)]))).rejects.toThrow();
  await expect(
    guestQueries(client, id, ShareLevel.APPROVE).query("file.find", bytes(2)),
  ).rejects.toThrow();
  await guestQueries(client, id, ShareLevel.MANAGE).query("file.find", bytes(2));
  expect(query.mock.calls[0]![0]).toBe("share.files");
  await expect(
    guestQueries(client, id, ShareLevel.MANAGE).query("file.list", bytes(2)),
  ).rejects.toThrow();
  expect(() => wrapShareCommand(bytes(9), bytes(1))).toThrow();
});

test("anonymous ownership needs its share and Noise key, and never matches a Network identity", () => {
  const guest = create(GuestSchema, { share: bytes(1, 16), device: bytes(3), anonymous: true });
  expect(ownsGuest(guest, bytes(1, 16), undefined, bytes(3))).toBe(true);
  expect(ownsGuest(guest, bytes(1, 16), bytes(2), bytes(3))).toBe(false);
  expect(ownsGuest(guest, bytes(1, 16), undefined, bytes(4))).toBe(false);
  expect(ownsGuest(guest, bytes(2, 16), undefined, bytes(3))).toBe(false);
});
