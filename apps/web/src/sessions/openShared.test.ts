import { fromBinary } from "@bufbuild/protobuf";
import { KeywireError, Roster } from "@openvandra/keywire";
import { AddSharedSchema, DOMAIN, encodeShareLink } from "@vandra/app";
import { afterEach, expect, test, vi } from "vitest";
import type { Device } from "../node/device.ts";
import { dialShare } from "./guestConnection.ts";
import { bytes, genesis, inviteFixture, network, now } from "./guestTestFixture.ts";
import { OpenSharedInvite } from "./openShared.ts";

vi.mock("./guestConnection.ts", () => ({ dialShare: vi.fn() }));
afterEach(() => {
  vi.useRealTimers();
  vi.clearAllMocks();
});

test("opening saves on our Node only after acceptance and retries a failed save without redeeming again", async () => {
  vi.setSystemTime(now);
  const share = bytes(7);
  const acceptInvite = vi.fn().mockResolvedValue(share);
  const close = vi.fn();
  vi.mocked(dialShare).mockResolvedValue({ acceptInvite, close } as never);
  const ownNode = {
    command: vi
      .fn()
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValue({ accepted: true, result: new Uint8Array() }),
  };
  const opening = new OpenSharedInvite(encodeShareLink(inviteFixture()));
  const signal = new AbortController().signal;
  const device = {
    network,
    keypair: { publicKey: bytes(3) },
    roster: Roster.open(network, [genesis], now, DOMAIN),
  } as unknown as Device;
  await expect(opening.open(device, ownNode, signal)).rejects.toThrow("offline");
  expect(close).toHaveBeenCalledOnce();
  expect(opening.accepted).toBe(true);
  expect(await opening.open(device, ownNode, signal)).toBe("09".repeat(16));
  expect(acceptInvite).toHaveBeenCalledOnce();
  // A Network's guest is named by its proof alone, never by data it sends.
  expect(acceptInvite.mock.calls[0]![2]).toMatchObject({ nameRecords: [] });
  expect(acceptInvite.mock.calls[0]![2].data).toBeUndefined();
  expect(ownNode.command.mock.calls[0]![0]).toBe("share.join");
  expect(fromBinary(AddSharedSchema, ownNode.command.mock.calls[0]![1]).share).toEqual(share);
});

test("refused acceptance closes the invite connection and never saves a share", async () => {
  vi.setSystemTime(now);
  const close = vi.fn();
  vi.mocked(dialShare).mockResolvedValue({
    acceptInvite: async () => {
      throw new KeywireError("refused");
    },
    close,
  } as never);
  const ownNode = { command: vi.fn() };
  const opening = new OpenSharedInvite(encodeShareLink(inviteFixture()));
  await expect(
    opening.open(
      {
        network,
        keypair: { publicKey: bytes(3) },
        roster: Roster.open(network, [genesis], now, DOMAIN),
      } as unknown as Device,
      ownNode,
      new AbortController().signal,
    ),
  ).rejects.toThrow("refused");
  expect(close).toHaveBeenCalledOnce();
  expect(ownNode.command).not.toHaveBeenCalled();
  expect(opening.accepted).toBe(false);
});

test("anonymous redemption rejects a bad name before dialing and sends a valid name as data", async () => {
  vi.setSystemTime(now);
  const { OpenAnonymousInvite } = await import("./openAnonymous.ts");
  const { storage } = await import("../node/storageFixture.ts");
  storage();
  const opening = new OpenAnonymousInvite(encodeShareLink(inviteFixture()));
  const signal = new AbortController().signal;
  await expect(opening.open("bad\nname", signal)).rejects.toThrow("Name");
  expect(dialShare).not.toHaveBeenCalled();
  const acceptInvite = vi.fn().mockResolvedValue(bytes(7));
  const close = vi.fn();
  vi.mocked(dialShare).mockResolvedValue({ acceptInvite, close } as never);
  await opening.open("Guest", signal);
  expect(acceptInvite.mock.calls[0]![2].data).toEqual(new TextEncoder().encode("Guest"));
  expect(close).toHaveBeenCalledOnce();
  vi.unstubAllGlobals();
});
