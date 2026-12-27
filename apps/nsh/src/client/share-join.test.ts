import { Uncertain } from "@openvandra/keywire/state";
import { expect, test } from "nsh/test";
import { createBlackholeRemote, installFakeClock } from "./blackhole-remote.ts";
import { SharingClient } from "./sharing.ts";

test("a timed out share redemption reports an unknown outcome even if the dial ignores abort", async () => {
  const clock = installFakeClock();
  const sharing = new SharingClient();
  sharing.attach(createBlackholeRemote().remote, "node");
  try {
    const result = sharing.redeem("invite", () => new Promise<string>(() => {})).catch((e) => e);
    await clock.advance(30000);
    const cause = await result;
    expect(cause instanceof Uncertain).toBe(true);
    expect(cause.message).toContain("unknown");
  } finally {
    sharing.attach();
    clock.restore();
  }
});

test("reopening an invitation checks an uncertain share.join without saving it twice", async () => {
  const bh = createBlackholeRemote();
  const sharing = new SharingClient();
  sharing.attach(bh.remote, "node");
  const id = Uint8Array.of(42);
  let attempts = 0;
  const save = async () => {
    attempts++;
    throw new Uncertain(id, "Save outcome unknown");
  };
  try {
    await expect(sharing.redeem("invite", save)).rejects.toThrow("unknown");
    await expect(sharing.redeem("invite", save)).rejects.toThrow("unknown");
    expect(bh.outcomeQueries).toEqual([id]);
    expect(attempts).toBe(1);
    bh.setOutcome(id, { state: "accepted", epoch: Uint8Array.of(1), digest: Uint8Array.of(2) });
    expect(await sharing.redeem("invite", save)).toBe("invite");
    expect(attempts).toBe(1);
  } finally {
    sharing.attach();
  }
});

for (const stop of [false, true]) {
  test(`an invitation keeps the inner save ID after ${stop ? "cancellation" : "timeout"}`, async () => {
    const clock = installFakeClock();
    const bh = createBlackholeRemote();
    const sharing = new SharingClient();
    sharing.attach(bh.remote, "node");
    const id = Uint8Array.of(17);
    const ac = new AbortController();
    let attempts = 0;
    try {
      const first = sharing
        .redeem(
          "invite",
          (signal) =>
            new Promise<string>((_, reject) => {
              attempts++;
              signal.addEventListener("abort", () => reject(new Uncertain(id, "sent")));
            }),
          ac.signal,
        )
        .catch((e) => e);
      if (stop) ac.abort();
      await clock.advance(30000);
      expect((await first) instanceof Uncertain).toBe(true);
      bh.setOutcome(id, { state: "accepted", epoch: Uint8Array.of(1), digest: Uint8Array.of(2) });
      const checked = await sharing
        .redeem("invite", async () => {
          attempts++;
          return "invite";
        })
        .catch((e) => e);
      expect(bh.outcomeQueries).toEqual([id]);
      expect(checked).toBe("invite");
      expect(attempts).toBe(1);
    } finally {
      sharing.attach();
      clock.restore();
    }
  });
}
