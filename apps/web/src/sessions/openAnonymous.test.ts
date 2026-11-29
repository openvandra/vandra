import { encodeShareLink } from "@vandra/app";
import { afterEach, expect, test, vi } from "vitest";
import {
  AnonymousShareLimitError,
  anonymousShares,
  loadAnonymousShare,
  saveAnonymousShare,
} from "./anonymousShares.ts";
import { dialShare } from "./guestConnection.ts";
import { bytes, inviteFixture, now } from "./guestTestFixture.ts";
import { OpenAnonymousInvite } from "./openAnonymous.ts";

vi.mock("./guestConnection.ts", () => ({ dialShare: vi.fn() }));
vi.mock("./anonymousShares.ts", async (original) => ({
  ...(await original<typeof import("./anonymousShares.ts")>()),
  anonymousShares: vi.fn().mockResolvedValue([]),
  loadAnonymousShare: vi.fn(),
  saveAnonymousShare: vi.fn(),
}));
afterEach(() => {
  vi.useRealTimers();
  vi.clearAllMocks();
});

test("anonymous acceptance retries storage with the same key, name and token", async () => {
  vi.setSystemTime(now);
  const acceptInvite = vi.fn().mockResolvedValue(bytes(7));
  const close = vi.fn();
  vi.mocked(dialShare).mockResolvedValue({ acceptInvite, close } as never);
  vi.mocked(saveAnonymousShare).mockRejectedValueOnce(new Error("full"));
  const open = new OpenAnonymousInvite(encodeShareLink(inviteFixture()));
  const signal = new AbortController().signal;
  await expect(open.open("Guest", signal)).rejects.toThrow("full");
  expect(open.accepted).toBe(true);
  await expect(open.open("Changed", signal)).resolves.toBe("09".repeat(16));
  expect(acceptInvite).toHaveBeenCalledOnce();
  // The name the guest gave travels as the invite's data, in UTF-8.
  expect(acceptInvite).toHaveBeenCalledWith(expect.any(Uint8Array), expect.any(Uint8Array), {
    data: new TextEncoder().encode("Guest"),
    signal,
  });
  expect(close).toHaveBeenCalledOnce();
  expect(vi.mocked(saveAnonymousShare).mock.calls[1]).toEqual(
    vi.mocked(saveAnonymousShare).mock.calls[0],
  );
});

test("invalid names never dial and failed redemption never saves", async () => {
  vi.setSystemTime(now);
  const open = new OpenAnonymousInvite(encodeShareLink(inviteFixture()));
  const signal = new AbortController().signal;
  await expect(open.open("é".repeat(33), signal)).rejects.toThrow();
  expect(dialShare).not.toHaveBeenCalled();
  const close = vi.fn();
  vi.mocked(dialShare).mockResolvedValue({
    close,
    acceptInvite: async () => {
      throw new Error("refused");
    },
  } as never);
  await expect(open.open("Guest", signal)).rejects.toThrow("refused");
  expect(close).toHaveBeenCalledOnce();
  expect(saveAnonymousShare).not.toHaveBeenCalled();
});

test("a saved share reopens without redemption and capacity is checked before spending an invite", async () => {
  vi.setSystemTime(now);
  const opening = () => new OpenAnonymousInvite(encodeShareLink(inviteFixture()));
  const signal = new AbortController().signal;
  vi.mocked(loadAnonymousShare).mockResolvedValueOnce({} as never);
  await expect(opening().open("Guest", signal)).resolves.toBe("09".repeat(16));
  expect(dialShare).not.toHaveBeenCalled();
  vi.mocked(anonymousShares).mockResolvedValueOnce(Array(64).fill({}));
  await expect(opening().open("Guest", signal)).rejects.toBeInstanceOf(AnonymousShareLimitError);
  expect(dialShare).not.toHaveBeenCalled();
});
