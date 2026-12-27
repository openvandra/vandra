import { create } from "@bufbuild/protobuf";
import { dialGuest, dialGuestRelay, KeywireError, Roster } from "@openvandra/keywire";
import { DOMAIN, QueuedMessageSchema, SharedSchema } from "@vandra/app";
import { afterEach, expect, test, vi } from "vitest";
import type { Device } from "../node/device.ts";
import { dialShare, GuestConnection, GuestConnections } from "./guestConnection.ts";
import { bytes, genesis, inviteFixture, network, now, shareFixture } from "./guestTestFixture.ts";
import { beginEdit, currentEdits, editKey, sharedEditNode } from "./translationEdits.ts";

vi.mock("@openvandra/keywire", async (original) => ({
  ...(await original<typeof import("@openvandra/keywire")>()),
  dialGuest: vi.fn(),
  dialGuestRelay: vi.fn(),
}));
afterEach(() => {
  vi.useRealTimers();
  vi.clearAllMocks();
});
const device = {
  network: network.slice(),
  keypair: { publicKey: bytes(4) },
  roster: Roster.open(network, [genesis], now, DOMAIN),
} as Device;

test("a failed direct path falls back to a relay; cancellation ends the path sequence", async () => {
  vi.setSystemTime(now);
  const link = inviteFixture();
  const roster = Roster.open(network, [genesis], now, DOMAIN);
  const conn = { close: vi.fn() };
  vi.mocked(dialGuest).mockRejectedValue(new Error("offline"));
  vi.mocked(dialGuestRelay).mockResolvedValue(conn as never);
  const signal = new AbortController().signal;
  expect(await dialShare(device, roster, link.reach!, link.invite, signal, link.inviteSeed)).toBe(
    conn,
  );
  expect(vi.mocked(dialGuest).mock.invocationCallOrder[0]).toBeLessThan(
    vi.mocked(dialGuestRelay).mock.invocationCallOrder[0]!,
  );
  const aborted = new AbortController();
  vi.mocked(dialGuestRelay).mockClear();
  vi.mocked(dialGuest).mockImplementation(async () => {
    aborted.abort();
    throw new Error("offline");
  });
  await expect(
    dialShare(device, roster, link.reach!, link.invite, aborted.signal, link.inviteSeed),
  ).rejects.toThrow();
  expect(dialGuestRelay).not.toHaveBeenCalled();
});

test("expiry closes the protocol client and a share has one retained connection", async () => {
  vi.useFakeTimers();
  vi.setSystemTime(now);
  const link = inviteFixture();
  const shared = create(SharedSchema, {
    id: bytes(9, 16),
    reach: link.reach,
    grant: { session: "synthetic", expiresMs: BigInt(now + 1000) },
  });
  const pool = new GuestConnections(device);
  const first = pool.acquire(shared);
  await Promise.resolve();
  await Promise.resolve();
  expect(pool.acquire(shared)).toBe(first);
  pool.release("09".repeat(16));
  expect(first.snapshot().state).not.toBe("closed");
  vi.advanceTimersByTime(1000);
  expect(first.snapshot().state).toBe("ended");
  expect(first.client?.state).toBe("closed");
  pool.close();
  // Closing while an asynchronous roster read is outstanding prevents a dial.
  const closed = new GuestConnection(shared, device);
  closed.close();
  expect(closed.client).toBeUndefined();
});

test("an anonymous identity sends no Network or roster selects no Network credentials", async () => {
  vi.setSystemTime(now);
  const link = inviteFixture();
  const identity = { keypair: device.keypair };
  vi.mocked(dialGuest).mockResolvedValue({ close() {} } as never);
  await dialShare(
    identity,
    undefined,
    link.reach!,
    link.invite,
    new AbortController().signal,
    link.inviteSeed,
  );
  expect(dialGuest).toHaveBeenCalledWith(
    expect.any(String),
    expect.objectContaining({ anonymous: true, keypair: identity.keypair }),
  );
  const opts = vi.mocked(dialGuest).mock.calls[0]![1];
  expect(opts.guestNetwork).toBeUndefined();
  expect(opts.roster).toBeUndefined();
});

test("share reconnects select the exact Noise key or Network identity and refuse crossing modes", async () => {
  vi.setSystemTime(now);
  const reach = inviteFixture().reach!;
  const signal = new AbortController().signal;
  const roster = Roster.open(network, [genesis], now, DOMAIN);
  const identity = { keypair: device.keypair };
  const anonymous = shareFixture(identity.keypair.publicKey, true);
  const networkShare = shareFixture(network);
  vi.mocked(dialGuest).mockResolvedValue({ close() {} } as never);
  await dialShare(identity, undefined, reach, anonymous, signal);
  await dialShare(device, roster, reach, networkShare, signal);
  vi.mocked(dialGuest).mockClear();
  for (const [who, token] of [
    [identity, networkShare],
    [device, anonymous],
    [identity, shareFixture(identity.keypair.publicKey)],
    [device, shareFixture(network, true)],
    [identity, shareFixture(bytes(99), true)],
  ] as const)
    await expect(dialShare(who, roster, reach, token, signal)).rejects.toMatchObject({
      code: "refused",
    });
  expect(dialGuest).not.toHaveBeenCalled();
});

test("a share ends on the Node's answer or a token refused before dialing; a failed dial keeps reconnecting", async () => {
  vi.setSystemTime(now);
  const identity = { keypair: device.keypair };
  const shared = create(SharedSchema, {
    id: bytes(9, 16),
    share: shareFixture(identity.keypair.publicKey, true),
    reach: inviteFixture().reach,
    grant: { session: "synthetic-session" },
  });
  vi.mocked(dialGuest).mockRejectedValue(new Error("offline"));
  vi.mocked(dialGuestRelay).mockRejectedValue(new Error("offline"));
  const key = editKey(sharedEditNode(shared), "synthetic-session", 2n);
  beginEdit(key, create(QueuedMessageSchema, { id: 2n, translation: { attempt: "first" } }));
  const offline = new GuestConnection(shared, identity);
  await vi.waitFor(() => expect(dialGuestRelay).toHaveBeenCalled());
  expect(offline.snapshot().state).not.toBe("ended");
  offline.close();
  expect(currentEdits().has(key)).toBe(true);

  vi.mocked(dialGuest).mockRejectedValue(new KeywireError("share-ended"));
  vi.mocked(dialGuestRelay).mockClear();
  const ended = new GuestConnection(shared, identity);
  await vi.waitFor(() => expect(ended.snapshot().state).toBe("ended"));
  expect(ended.client?.state).toBe("closed");
  expect(currentEdits().has(key)).toBe(false);
  // The Node's answer on the direct path is final: no relay is tried.
  expect(dialGuestRelay).not.toHaveBeenCalled();

  vi.mocked(dialGuest).mockClear();
  const notOurs = new GuestConnection(
    create(SharedSchema, { ...shared, share: shareFixture(bytes(99), true) }),
    identity,
  );
  await vi.waitFor(() => expect(notOurs.snapshot().state).toBe("ended"));
  const corrupt = new GuestConnection(
    create(SharedSchema, { ...shared, share: bytes(1, 120) }),
    identity,
  );
  await vi.waitFor(() => expect(corrupt.snapshot().state).toBe("ended"));
  expect(dialGuest).not.toHaveBeenCalled();
});
