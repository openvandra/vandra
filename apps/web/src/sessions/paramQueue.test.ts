import type { CommandOutcome } from "@openvandra/keywire/state";
import { describe, expect, test } from "vitest";
import {
  AccountSwitchGuard,
  LatestGuard,
  PermissionQueue,
  type PermissionResult,
} from "./paramQueue.ts";

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

describe("LatestGuard", () => {
  test("ignores stale responses once a newer request starts or resets", () => {
    const guard = new LatestGuard();
    const first = guard.next();
    const second = guard.next();
    expect(guard.isCurrent(first)).toBe(false);
    expect(guard.isCurrent(second)).toBe(true);
    guard.reset();
    expect(guard.isCurrent(second)).toBe(false);
  });
});

describe("AccountSwitchGuard", () => {
  test("blocks re-entry during an active switch and cleans up by independent switch id even if LatestGuard advances", () => {
    const modelGuard = new LatestGuard();
    const switchGuard = new AccountSwitchGuard();

    const switchId = switchGuard.begin("Account B");
    expect(switchId).toBeDefined();
    expect(switchGuard.switching).toBe(true);
    expect(switchGuard.label).toBe("Account B");

    // Re-entrant switch or secondary model/effort submission sees switching=true.
    expect(switchGuard.begin("Account C")).toBeUndefined();
    const firstModelSeq = modelGuard.next();
    // Simulate an unrelated modelGuard tick; switch cleanup must remain independent.
    modelGuard.next();
    expect(modelGuard.isCurrent(firstModelSeq)).toBe(false);

    expect(switchGuard.finish(switchId!)).toBe(true);
    expect(switchGuard.switching).toBe(false);
    expect(switchGuard.label).toBeUndefined();
  });

  test("reset invalidates an in-flight switch so stale finish does not clear a newer session's switch", () => {
    const switchGuard = new AccountSwitchGuard();
    const oldId = switchGuard.begin("Account B");
    expect(oldId).toBeDefined();

    switchGuard.reset();
    expect(switchGuard.switching).toBe(false);

    const newId = switchGuard.begin("Account C");
    expect(newId).toBeDefined();
    expect(switchGuard.finish(oldId!)).toBe(false);
    expect(switchGuard.switching).toBe(true);
    expect(switchGuard.label).toBe("Account C");

    expect(switchGuard.finish(newId!)).toBe(true);
    expect(switchGuard.switching).toBe(false);
  });
});

describe("PermissionQueue", () => {
  test("serializes rapid A -> B -> C clicks using the latest pending send and onResult closures", async () => {
    const queue = new PermissionQueue(1n);
    const sent: Array<{ tag: string; level: string; rev: bigint }> = [];
    const results: Array<{ tag: string; result: PermissionResult }> = [];
    const first = deferred<CommandOutcome>();
    const second = deferred<CommandOutcome>();

    const p1 = queue.submit(
      "auto",
      1n,
      (level, rev) => {
        sent.push({ tag: "s1", level, rev });
        return first.promise;
      },
      (result) => results.push({ tag: "r1", result }),
    );
    void queue.submit(
      "plan",
      1n,
      (level, rev) => {
        sent.push({ tag: "s2", level, rev });
        return Promise.resolve({ accepted: true });
      },
      (result) => results.push({ tag: "r2", result }),
    );
    void queue.submit(
      "full",
      1n,
      (level, rev) => {
        sent.push({ tag: "s3", level, rev });
        return second.promise;
      },
      (result) => results.push({ tag: "r3", result }),
    );

    expect(sent).toEqual([{ tag: "s1", level: "auto", rev: 1n }]);
    first.resolve({ accepted: true });
    await Promise.resolve();
    await Promise.resolve();

    // Only the latest queued item ("full") runs next with its own send/onResult at revision 2n.
    expect(sent).toEqual([
      { tag: "s1", level: "auto", rev: 1n },
      { tag: "s3", level: "full", rev: 2n },
    ]);
    expect(results).toEqual([]);

    second.resolve({ accepted: true });
    await p1;
    expect(results).toEqual([{ tag: "r3", result: { accepted: true, level: "full" } }]);
  });

  test("halts queued clicks when an external revision conflict rejects the in-flight request", async () => {
    const queue = new PermissionQueue(1n);
    const sent: Array<{ level: string; rev: bigint }> = [];
    const results: PermissionResult[] = [];
    const first = deferred<CommandOutcome>();

    const p1 = queue.submit(
      "auto",
      1n,
      (level, rev) => {
        sent.push({ level, rev });
        return first.promise;
      },
      (r) => results.push(r),
    );
    void queue.submit(
      "full",
      1n,
      (level, rev) => {
        sent.push({ level, rev });
        return Promise.resolve({ accepted: true });
      },
      (r) => results.push(r),
    );

    // Another client advances server revision to 2n before our v1 request gets its stale reply.
    queue.sync(2n);
    first.resolve({ accepted: false, code: "stale", message: "stale" });
    await p1;

    // Must NOT send "full" with v2 to overwrite the external actor's change.
    expect(sent).toEqual([{ level: "auto", rev: 1n }]);
    expect(results).toEqual([
      { accepted: false, level: "full", message: "stale", conflict: true, transportError: false },
    ]);
  });

  test("halts queued clicks when mirror advances past our own confirmed revision", async () => {
    const queue = new PermissionQueue(1n);
    const sent: Array<{ level: string; rev: bigint }> = [];
    const results: PermissionResult[] = [];
    const first = deferred<CommandOutcome>();

    const p1 = queue.submit(
      "auto",
      1n,
      (level, rev) => {
        sent.push({ level, rev });
        return first.promise;
      },
      (r) => results.push(r),
    );
    void queue.submit(
      "full",
      1n,
      (level, rev) => {
        sent.push({ level, rev });
        return Promise.resolve({ accepted: true });
      },
      (r) => results.push(r),
    );

    // Our own request advances 1n -> 2n, while another client moves it further to 3n.
    queue.sync(3n);
    first.resolve({ accepted: true });
    await p1;

    expect(sent).toEqual([{ level: "auto", rev: 1n }]);
    expect(results).toEqual([
      { accepted: false, level: "full", message: "", conflict: true, transportError: false },
    ]);

    // Stale clicks at 1n/2n remain blocked with zero sends.
    await queue.submit(
      "full",
      2n,
      async (level, rev) => {
        sent.push({ level, rev });
        return { accepted: true };
      },
      (r) => results.push(r),
    );
    expect(sent).toEqual([{ level: "auto", rev: 1n }]);
    expect(results.at(-1)).toEqual({
      accepted: false,
      level: "full",
      message: "",
      conflict: true,
      transportError: false,
    });

    // Re-choosing downgrade at the fresh revision 3n must succeed with rev 3n.
    await queue.submit(
      "ask",
      3n,
      async (level, rev) => {
        sent.push({ level, rev });
        return { accepted: true };
      },
      (r) => results.push(r),
    );
    expect(sent).toEqual([
      { level: "auto", rev: 1n },
      { level: "ask", rev: 3n },
    ]);
    expect(results.at(-1)).toEqual({ accepted: true, level: "ask" });
  });

  test("reports conflict on late accept without pending after sync(3n) and allows fresh 3n downgrade", async () => {
    const queue = new PermissionQueue(1n);
    const sent: Array<{ level: string; rev: bigint }> = [];
    const results: PermissionResult[] = [];
    const first = deferred<CommandOutcome>();

    const p1 = queue.submit(
      "auto",
      1n,
      (level, rev) => {
        sent.push({ level, rev });
        return first.promise;
      },
      (r) => results.push(r),
    );

    // Another client moves the session to 3n before our v1 accept returns.
    queue.sync(3n);
    first.resolve({ accepted: true });
    await p1;

    // Must NOT misreport accepted:true or rebuild an obsolete chain ending at 2n.
    expect(sent).toEqual([{ level: "auto", rev: 1n }]);
    expect(results).toEqual([
      { accepted: false, level: "auto", message: "", conflict: true, transportError: false },
    ]);

    // Lagging click at 1n/2n must still be rejected fail-closed with zero sends.
    await queue.submit(
      "full",
      2n,
      async (level, rev) => {
        sent.push({ level, rev });
        return { accepted: true };
      },
      (r) => results.push(r),
    );
    expect(sent).toEqual([{ level: "auto", rev: 1n }]);
    expect(results.at(-1)).toEqual({
      accepted: false,
      level: "full",
      message: "",
      conflict: true,
      transportError: false,
    });

    // User re-selects downgrade at fresh revision 3n: must send once at rev 3n.
    await queue.submit(
      "ask",
      3n,
      async (level, rev) => {
        sent.push({ level, rev });
        return { accepted: true };
      },
      (r) => results.push(r),
    );
    expect(sent).toEqual([
      { level: "auto", rev: 1n },
      { level: "ask", rev: 3n },
    ]);
    expect(results.at(-1)).toEqual({ accepted: true, level: "ask" });
  });

  test("keeps expected revision monotonic across lagging idle syncs", async () => {
    const queue = new PermissionQueue(1n);
    const sent: Array<{ level: string; rev: bigint }> = [];

    await queue.submit(
      "auto",
      1n,
      async (level, rev) => {
        sent.push({ level, rev });
        return { accepted: true };
      },
      () => {},
    );
    // Lagging mirror still reports 1n while queue is idle; must not downgrade from 2n.
    queue.sync(1n);

    await queue.submit(
      "full",
      1n,
      async (level, rev) => {
        sent.push({ level, rev });
        return { accepted: true };
      },
      () => {},
    );
    expect(sent).toEqual([
      { level: "auto", rev: 1n },
      { level: "full", rev: 2n },
    ]);
  });

  test("rejects a lagging click fail-closed after an external downgrade advances revision", async () => {
    const queue = new PermissionQueue(1n);
    const sent: Array<{ level: string; rev: bigint }> = [];
    const results: PermissionResult[] = [];

    // Another client downgrades permissions and advances revision 1n -> 2n.
    queue.sync(2n);

    // A lagging callback or stale mirror triggers a click bound to revision 1n.
    await queue.submit(
      "full",
      1n,
      async (level, rev) => {
        sent.push({ level, rev });
        return { accepted: true };
      },
      (r) => results.push(r),
    );

    expect(sent).toEqual([]);
    expect(results).toEqual([
      { accepted: false, level: "full", message: "", conflict: true, transportError: false },
    ]);

    // Once the user chooses again at the new revision 2n, it proceeds normally.
    await queue.submit(
      "ask",
      2n,
      async (level, rev) => {
        sent.push({ level, rev });
        return { accepted: true };
      },
      (r) => results.push(r),
    );
    expect(sent).toEqual([{ level: "ask", rev: 2n }]);
    expect(results.at(-1)).toEqual({ accepted: true, level: "ask" });
  });

  test("breaks our own confirmed chain once an external change advances past it", async () => {
    const queue = new PermissionQueue(1n);
    const sent: Array<{ level: string; rev: bigint }> = [];
    const results: PermissionResult[] = [];

    // Local click advances 1n -> 2n.
    await queue.submit(
      "auto",
      1n,
      async (level, rev) => {
        sent.push({ level, rev });
        return { accepted: true };
      },
      (r) => results.push(r),
    );
    // Another client then downgrades 2n -> 3n.
    queue.sync(3n);

    // Lagging clicks at either 1n or 2n must fail-closed with zero sends.
    await queue.submit(
      "full",
      2n,
      async (level, rev) => {
        sent.push({ level, rev });
        return { accepted: true };
      },
      (r) => results.push(r),
    );
    expect(sent).toEqual([{ level: "auto", rev: 1n }]);
    expect(results.at(-1)).toEqual({
      accepted: false,
      level: "full",
      message: "",
      conflict: true,
      transportError: false,
    });
  });

  test("halts pending clicks on transport error instead of sending into an uncertain state", async () => {
    const queue = new PermissionQueue(1n);
    const sent: Array<{ level: string; rev: bigint }> = [];
    const results: PermissionResult[] = [];
    const first = deferred<CommandOutcome>();

    const p1 = queue.submit(
      "auto",
      1n,
      (level, rev) => {
        sent.push({ level, rev });
        return first.promise;
      },
      (r) => results.push(r),
    );
    void queue.submit(
      "full",
      1n,
      (level, rev) => {
        sent.push({ level, rev });
        return Promise.resolve({ accepted: true });
      },
      (r) => results.push(r),
    );

    first.reject(new Error("transport"));
    await p1;
    expect(sent).toEqual([{ level: "auto", rev: 1n }]);
    expect(results).toEqual([
      {
        accepted: false,
        level: "full",
        message: "transport",
        conflict: false,
        transportError: true,
      },
    ]);
  });

  test("invalidate on unmount cancels queued RPCs and suppresses in-flight callbacks", async () => {
    const queue = new PermissionQueue(1n);
    const sent: Array<{ level: string; rev: bigint }> = [];
    const results: PermissionResult[] = [];
    const first = deferred<CommandOutcome>();

    const p1 = queue.submit(
      "auto",
      1n,
      (level, rev) => {
        sent.push({ level, rev });
        return first.promise;
      },
      (r) => results.push(r),
    );
    void queue.submit(
      "full",
      1n,
      (level, rev) => {
        sent.push({ level, rev });
        return Promise.resolve({ accepted: true });
      },
      (r) => results.push(r),
    );

    queue.invalidate();
    first.resolve({ accepted: true });
    await p1;

    expect(sent).toEqual([{ level: "auto", rev: 1n }]);
    expect(results).toEqual([]);
  });

  test("reset on session switch drops old completions and binds to the new session revision", async () => {
    const queue = new PermissionQueue(1n);
    const sent: Array<{ level: string; rev: bigint }> = [];
    const results: PermissionResult[] = [];
    const first = deferred<CommandOutcome>();

    const p1 = queue.submit(
      "auto",
      1n,
      (level, rev) => {
        sent.push({ level, rev });
        return first.promise;
      },
      (r) => results.push(r),
    );
    queue.reset(5n);
    first.resolve({ accepted: false, code: "stale", message: "old" });
    await p1;
    expect(results).toEqual([]);

    await queue.submit(
      "ask",
      5n,
      async (level, rev) => {
        sent.push({ level, rev });
        return { accepted: true };
      },
      (r) => results.push(r),
    );
    expect(sent).toEqual([
      { level: "auto", rev: 1n },
      { level: "ask", rev: 5n },
    ]);
    expect(results).toEqual([{ accepted: true, level: "ask" }]);
  });
});
