import { create, toBinary } from "@bufbuild/protobuf";
import { Failure, State, Uncertain } from "@openvandra/keywire/state";
import {
  API,
  BrowserTabSchema,
  DirectoriesSchema,
  declared,
  decodeShareLink,
  ReachSchema,
  RelaysSchema,
  SharedSchema,
  SharedSessionSchema,
  ShareInvitationSchema,
  ShareLevel,
  UpdateSchema,
  UpdateState,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { shareId } from "../../../web/src/sessions/guestModel.ts";
import { createBlackholeRemote, installFakeClock } from "./blackhole-remote.ts";
import { NativeBrowser } from "./browser.ts";
import { CommandTracker, DeviceCommands } from "./device-commands.ts";
import { ExitClient } from "./exits.ts";
import { FolderBrowser } from "./folder-browser.ts";
import { NativeGuest } from "./guest.ts";
import { NetworkSettingsClient } from "./network-settings.ts";
import { ProjectClient } from "./projects.ts";
import { SharingClient } from "./sharing.ts";
import {
  CancelledError,
  COMMAND_TIMEOUT_MS,
  commandWithin,
  READ_TIMEOUT_MS,
  readWithin,
  TimeoutError,
  within,
  withinControl,
  withSignal,
} from "./timeout.ts";

const epoch = new Uint8Array([1]);
const digest = new Uint8Array([2]);

test("shared within/readWithin times out retryably, cancels cleanly, and releases late values", async () => {
  const clock = installFakeClock();
  try {
    let resolveLate!: (v: string) => void;
    let released = "";
    const handle = withinControl(
      () =>
        new Promise<string>((resolve) => {
          resolveLate = resolve;
        }),
      {
        ms: 500,
        timeoutMessage: "Read timed out.",
        release: (v) => {
          released = v;
        },
      },
    );
    const caught = handle.result.catch((err) => err);
    await clock.advance(500);
    const err = await caught;
    expect(err instanceof TimeoutError).toBe(true);
    expect(err.message).toBe("Read timed out.");
    expect(clock.pendingTimers()).toBe(0);

    resolveLate("late-resource");
    await handle.settled;
    expect(released).toBe("late-resource");

    // Signal cancellation aborts immediately without waiting for timeout.
    const ac = new AbortController();
    let seenAborted = false;
    const cancelled = readWithin(
      (sig) =>
        new Promise<string>(() => {
          sig.addEventListener("abort", () => {
            seenAborted = true;
          });
        }),
      { ms: READ_TIMEOUT_MS, signal: ac.signal },
    ).catch((e) => e);
    ac.abort();
    const cancelErr = await cancelled;
    expect(cancelErr instanceof CancelledError).toBe(true);
    expect(seenAborted).toBe(true);
    expect(clock.pendingTimers()).toBe(0);

    // Simple within() overload compatible with outbox-storing.
    const p = within(new Promise<number>(() => {}), "Storage wait timed out.", 300).catch((e) => e);
    await clock.advance(300);
    expect((await p).message).toBe("Storage wait timed out.");
  } finally {
    clock.restore();
  }
});

test("commandWithin turns write timeout into Uncertain with command ID and stops auto-resend", async () => {
  const clock = installFakeClock();
  try {
    const bh = createBlackholeRemote({ mode: "blackhole" });
    let lateSeen = false;
    const p = commandWithin(
      (sig) =>
        withSignal(bh.remote, sig).command(declared(API.deviceRevoke).name, new Uint8Array()),
      {
        ms: COMMAND_TIMEOUT_MS,
        remote: bh.remote,
        onLate: () => {
          lateSeen = true;
        },
      },
    ).catch((e) => e);

    expect(bh.calls.length).toBe(1);
    expect(bh.pendingCount()).toBe(1);
    const wireId = bh.calls[0]!.id!;

    await clock.advance(COMMAND_TIMEOUT_MS);
    const err = await p;
    expect(err instanceof Uncertain).toBe(true);
    expect([...(err as Uncertain).id]).toEqual([...wireId]);
    // Signal was aborted so keywire's outbox stops resending automatically.
    expect(bh.calls[0]!.aborted).toBe(true);
    expect(bh.pendingCount()).toBe(0);

    // Late resolution is delivered to onLate.
    bh.calls[0]!.resolve({ accepted: true, result: new Uint8Array() });
    await clock.advance(0);
    expect(lateSeen).toBe(true);
  } finally {
    clock.restore();
  }
});

test("CommandTracker isolates distinct resources and actions, evicts settled entries, and preserves unsettled entries", async () => {
  const clock = installFakeClock();
  try {
    const tracker = new DeviceCommands(() => {});
    const bh = createBlackholeRemote({ mode: "blackhole" });

    // Start rename on device A (never replies -> will time out to uncertain).
    const renameA = tracker
      .run(
        "node-1",
        "dev-a",
        "rename",
        (sig) => withSignal(bh.remote, sig).command(declared(API.deviceRename).name),
        { remote: bh.remote },
      )
      .catch((e) => e);

    // While dev-a rename is pending, dev-a revoke AND dev-b rename both proceed freely!
    await tracker.run("node-1", "dev-a", "revoke", async () => ({ accepted: true }));
    await tracker.run("node-1", "dev-b", "rename", async () => ({ accepted: true }));
    expect(tracker.get("node-1", "dev-a", "rename")?.phase).toBe("pending");
    expect(tracker.get("node-1", "dev-a", "revoke")?.phase).toBe("accepted");
    expect(tracker.get("node-1", "dev-b", "rename")?.phase).toBe("accepted");

    // Duplicate (dev-a, rename) is still blocked while pending.
    await expect(
      tracker.run("node-1", "dev-a", "rename", async () => ({ accepted: true })),
    ).rejects.toThrow("not been reconciled");

    // Advance fake clock past timeout -> dev-a rename turns uncertain with real command ID.
    await clock.advance(COMMAND_TIMEOUT_MS);
    const err = await renameA;
    expect(err instanceof Uncertain).toBe(true);
    expect(tracker.get("node-1", "dev-a", "rename")?.phase).toBe("uncertain");

    // Reconcile via check() using the preserved command ID.
    bh.setOutcome((err as Uncertain).id, { state: "accepted", epoch, digest });
    await tracker.check("node-1", "dev-a", bh.remote, "rename");
    expect(tracker.get("node-1", "dev-a", "rename")?.phase).toBe("accepted");

    // Run 600 settled commands: settled entries auto-evict, never throwing "Too many".
    for (let i = 0; i < 600; i++) {
      await tracker.run("node-1", `settled-${i}`, "rename", async () => ({ accepted: true }));
    }

    // Pending and uncertain commands are NEVER evicted by settled entries.
    const unsettled = tracker
      .run("node-1", "keep-me", "revoke", async () => {
        throw new Uncertain(new Uint8Array(16).fill(7), "lost");
      })
      .catch(() => {});
    await unsettled;
    for (let i = 0; i < 600; i++) {
      await tracker.run("node-1", `churn-${i}`, "rename", async () => ({ accepted: true }));
    }
    expect(tracker.get("node-1", "keep-me", "revoke")?.phase).toBe("uncertain");

    // User can explicitly abandon (let go of) an uncertain command.
    expect(tracker.abandon("node-1", "keep-me", "revoke")).toBe(true);
    expect(tracker.get("node-1", "keep-me", "revoke")).toBeUndefined();
    await tracker.run("node-1", "keep-me", "revoke", async () => ({ accepted: true }));
    expect(tracker.get("node-1", "keep-me", "revoke")?.phase).toBe("accepted");
  } finally {
    clock.restore();
  }
});

test("CommandTracker accepts late outcomes for uncertain commands without overwriting newer state", async () => {
  const clock = installFakeClock();
  try {
    const tracker = new CommandTracker<"rename" | "compact">(() => {});
    const bh = createBlackholeRemote({ mode: "blackhole" });

    // Case 1: late outcome settles an still-uncertain command.
    const p1 = tracker
      .run(
        "n1",
        "s1",
        "rename",
        (sig) => withSignal(bh.remote, sig).command(declared(API.sessionUpdate).name),
        { remote: bh.remote },
      )
      .catch((e) => e);
    await clock.advance(COMMAND_TIMEOUT_MS);
    expect((await p1) instanceof Uncertain).toBe(true);
    expect(tracker.get("n1", "s1", "rename")?.phase).toBe("uncertain");

    bh.calls[0]!.resolve({ accepted: true, result: new Uint8Array() });
    await clock.advance(0);
    expect(tracker.get("n1", "s1", "rename")?.phase).toBe("accepted");

    // Case 2: if user abandons & starts a newer command, stale late result does NOT overwrite it.
    const p2 = tracker
      .run(
        "n1",
        "s2",
        "rename",
        (sig) => withSignal(bh.remote, sig).command(declared(API.sessionUpdate).name),
        { remote: bh.remote },
      )
      .catch((e) => e);
    await clock.advance(COMMAND_TIMEOUT_MS);
    expect((await p2) instanceof Uncertain).toBe(true);
    tracker.abandon("n1", "s2", "rename");

    // Start a brand-new rename that succeeds.
    await tracker.run("n1", "s2", "rename", async () => ({ accepted: true }));
    expect(tracker.get("n1", "s2", "rename")?.phase).toBe("accepted");

    // Now the stale first call rejects late — must NOT overwrite "accepted".
    bh.calls[1]!.resolve({ accepted: false, code: "stale", message: "Old rejection" });
    await clock.advance(0);
    expect(tracker.get("n1", "s2", "rename")?.phase).toBe("accepted");

    // Case 3: slow command (timeoutMs: 0, e.g. compact) is NOT cut off by short timeout.
    const slow = tracker.run(
      "n1",
      "s3",
      "compact",
      (sig) => withSignal(bh.remote, sig).command(declared(API.sessionCompact).name),
      { remote: bh.remote, timeoutMs: 0 },
    );
    await clock.advance(COMMAND_TIMEOUT_MS * 4);
    expect(tracker.get("n1", "s3", "compact")?.phase).toBe("pending");
    bh.calls[2]!.resolve({ accepted: true, result: new Uint8Array() });
    await slow;
    expect(tracker.get("n1", "s3", "compact")?.phase).toBe("accepted");
  } finally {
    clock.restore();
  }
});

test("blackhole clients unlock on timeout while slow operations are not cut off early", async () => {
  const clock = installFakeClock();
  try {
    const bh = createBlackholeRemote({ mode: "blackhole" });

    // 1. FolderBrowser read times out -> loading becomes false and error is retryable.
    const folders = new FolderBrowser(
      (path, _hidden, sig) =>
        withSignal(bh.remote, sig)
          .query(declared(API.fileList).name, new Uint8Array())
          .then(() => create(DirectoriesSchema, { path, home: "/work/sample", dirs: [] })),
      () => {},
      { notFound: "Not found", invalid: "Invalid", failed: "Failed: {error}", limit: "Limit" },
    );
    const openFolders = folders.open("");
    expect(folders.state.loading).toBe(true);
    await clock.advance(READ_TIMEOUT_MS);
    await openFolders;
    expect(folders.state.loading).toBe(false);
    expect(folders.state.error).toContain("Failed:");

    // 2. NetworkSettingsClient: rename times out to Uncertain & unlocks; installUpdate is slow (no short timeout).
    const settings = new NetworkSettingsClient();
    settings.attach(bh.remote, "node-1");
    const renamePromise = settings.rename("New Name").catch((e) => e);
    expect(settings.snapshot.pendingActions.has("rename")).toBe(true);
    // Installing update runs independently and is NOT cut off at COMMAND_TIMEOUT_MS.
    const installPromise = settings.installUpdate(false);
    expect(settings.snapshot.pendingActions.has("update:install")).toBe(true);

    await clock.advance(COMMAND_TIMEOUT_MS);
    expect((await renamePromise) instanceof Uncertain).toBe(true);
    expect(settings.snapshot.pendingActions.has("rename")).toBe(false);
    // installUpdate is STILL pending (not killed by short timeout).
    expect(settings.snapshot.pendingActions.has("update:install")).toBe(true);

    const installCall = bh.calls.find((c) => c.name === declared(API.nodeInstallUpdate).name)!;
    installCall.resolve({
      accepted: true,
      result: toBinary(UpdateSchema, create(UpdateSchema, { state: UpdateState.READY })),
    });
    await installPromise;
    expect(settings.snapshot.pendingActions.has("update:install")).toBe(false);
    settings.attach(undefined);

    // 3. ExitClient: revoke A does not block revoke B, and both unlock on timeout.
    const exits = new ExitClient();
    exits.attach(bh.remote);
    const rev1 = exits.revoke(new Uint8Array([1])).catch((e) => e);
    const rev2 = exits.revoke(new Uint8Array([2])).catch((e) => e);
    expect(exits.snapshot.pendingActions.has("lending:revoke:01")).toBe(true);
    expect(exits.snapshot.pendingActions.has("lending:revoke:02")).toBe(true);
    await clock.advance(COMMAND_TIMEOUT_MS);
    await rev1;
    await rev2;
    expect(exits.snapshot.pending).toBe(false);
    exits.attach(undefined);

    // 4. ProjectClient: listWorktrees read times out without blocking remove; addWorktree is slow (no short timeout).
    const projects = new ProjectClient();
    projects.attach(bh.remote, "node-1");
    projects.select(true, "/repo");
    const removeP = projects.remove("/repo").catch((e) => e);
    const createWt = projects.create("feat", "main");
    await clock.advance(COMMAND_TIMEOUT_MS);
    expect((await removeP) instanceof Uncertain).toBe(true);
    expect(projects.snapshot.refreshing).toBe(false);
    // addWorktree is STILL pending (not killed by short timeout).
    expect(projects.snapshot.pending).toBe(true);
    const wtCall = bh.calls.find((c) => c.name === declared(API.worktreeAdd).name)!;
    wtCall.resolve({ accepted: true, result: new Uint8Array() });
    await createWt;
    expect(projects.snapshot.pending).toBe(false);
    projects.attach(undefined);

    // 5. NativeBrowser: openBrowserPage times out to uncertain, adoptCurrentTabs unlocks it.
    const browser = new NativeBrowser();
    browser.attach(bh.remote);
    browser.select(true);
    browser.newTab();
    const tabId = browser.snapshot.active!;
    const nav = browser.navigate(tabId, "https://example.com/", "address");
    await clock.advance(COMMAND_TIMEOUT_MS);
    await nav;
    expect(browser.snapshot.uncertain).toEqual([tabId]);
    // Late reply settles uncertain cleanly if not yet adopted.
    const openCall = bh.calls.find((c) => c.name === declared(API.browserOpen).name)!;
    openCall.resolve({
      accepted: true,
      result: toBinary(BrowserTabSchema, create(BrowserTabSchema, { id: "remote-tab" })),
    });
    await clock.advance(0);
    expect(browser.snapshot.uncertain).toEqual([]);
    browser.attach(undefined);
  } finally {
    clock.restore();
  }
});

test("concurrent share creations bind independent wire IDs and reconcile opposite outcomes accurately", async () => {
  const clock = installFakeClock();
  try {
    const relaysBytes = toBinary(
      RelaysSchema,
      create(RelaysSchema, { urls: ["https://relay.example.com"], states: [] }),
    );
    const bh = createBlackholeRemote({
      mode: "blackhole",
      allow: [declared(API.relayList).name],
      answer: async (name) => {
        if (name === declared(API.relayList).name) return relaysBytes;
        return new Uint8Array();
      },
    });
    const reach = create(ReachSchema, {
      network: new Uint8Array(32).fill(1),
      nodeKey: new Uint8Array(32).fill(2),
    });
    const sharing = new SharingClient();
    sharing.attach(bh.remote, "node-1", reach, "https://app.example.com");

    const choice = {
      level: ShareLevel.VIEW,
      expiresMs: 0n,
      scope: { kind: "whole" as const },
      review: false,
    };

    // Start share A at t=0, then share B at t=1000 on the same Remote so B sits
    // at the tail of pendingCommands() when A expires.
    const shareA = sharing.create("sess-a", "Session A", [], choice).catch((e) => e);
    await clock.advance(0);
    await clock.advance(1000);
    const shareB = sharing.create("sess-b", "Session B", [], choice).catch((e) => e);
    await clock.advance(0);

    const inviteCalls = bh.calls.filter((c) => c.name === declared(API.shareInvite).name);
    expect(inviteCalls.length).toBe(2);
    const idA = inviteCalls[0]!.id!;
    const idB = inviteCalls[1]!.id!;
    expect([...idA]).not.toEqual([...idB]);

    // A times out first while B is still pending at the end of pendingCommands().
    await clock.advance(COMMAND_TIMEOUT_MS - 1000);
    const errA = await shareA;
    expect(errA instanceof Uncertain).toBe(true);
    expect([...(errA as Uncertain).id]).toEqual([...idA]);
    expect(sharing.unconfirmed("sess-a")).toBe(true);

    // B times out 1000ms later with its own wire ID.
    await clock.advance(1000);
    const errB = await shareB;
    expect(errB instanceof Uncertain).toBe(true);
    expect([...(errB as Uncertain).id]).toEqual([...idB]);
    expect(sharing.unconfirmed("sess-b")).toBe(true);

    // Set opposite outcomes by each call's independent wire ID:
    // A accepted with tokenA, B rejected.
    const tokenA = new Uint8Array([0xaa, 0x11, 0x22, 0x33]);
    bh.setOutcome(idA, {
      state: "accepted",
      epoch,
      digest,
      result: toBinary(ShareInvitationSchema, create(ShareInvitationSchema, { token: tokenA })),
    });
    bh.setOutcome(idB, {
      state: "rejected",
      epoch,
      digest,
      code: "denied",
      message: "Share B refused",
    });

    // Checking A queries ONLY idA, produces a valid link containing tokenA, and leaves B untouched.
    const linkA = await sharing.checkCreated("sess-a");
    expect(bh.outcomeQueries.length).toBe(1);
    expect([...bh.outcomeQueries[0]!]).toEqual([...idA]);
    expect(typeof linkA).toBe("string");
    const decodedA = decodeShareLink(linkA!.slice(linkA!.indexOf("#/share/") + 8));
    expect([...decodedA.invite]).toEqual([...tokenA]);
    expect(decodedA.inviteSeed.length).toBeGreaterThan(0);
    expect(sharing.unconfirmed("sess-a")).toBe(false);
    expect(sharing.unconfirmed("sess-b")).toBe(true);

    // Checking B queries ONLY idB and rejects without having unlocked A earlier.
    await expect(sharing.checkCreated("sess-b")).rejects.toThrow("Share B refused");
    expect(bh.outcomeQueries.length).toBe(2);
    expect([...bh.outcomeQueries[1]!]).toEqual([...idB]);
    expect(sharing.unconfirmed("sess-b")).toBe(false);

    // Late reconciliation: B2 accepted late (onLate stores link), A2 rejected late (onLateError unlocks).
    const shareA2 = sharing.create("sess-a2", "Session A2", [], choice).catch((e) => e);
    const shareB2 = sharing.create("sess-b2", "Session B2", [], choice).catch((e) => e);
    await clock.advance(0);
    const secondCalls = bh.calls.filter((c) => c.name === declared(API.shareInvite).name).slice(2);
    expect(secondCalls.length).toBe(2);
    await clock.advance(COMMAND_TIMEOUT_MS);
    await shareA2;
    await shareB2;
    expect(sharing.unconfirmed("sess-a2")).toBe(true);
    expect(sharing.unconfirmed("sess-b2")).toBe(true);

    // Late Failure on A2 unlocks A2; late acceptance on B2 yields B2's exact link on checkCreated.
    secondCalls[0]!.reject(new Failure("denied", "A2 rejected late"));
    const tokenB2 = new Uint8Array([0xbb, 0x44, 0x55, 0x66]);
    secondCalls[1]!.resolve({
      accepted: true,
      result: toBinary(ShareInvitationSchema, create(ShareInvitationSchema, { token: tokenB2 })),
    });
    await clock.advance(0);
    expect(sharing.unconfirmed("sess-a2")).toBe(false);
    expect(sharing.snapshot.error).toContain("A2 rejected late");
    const queriesBeforeB2 = bh.outcomeQueries.length;
    const linkB2 = await sharing.checkCreated("sess-b2");
    expect(bh.outcomeQueries.length).toBe(queriesBeforeB2);
    const decodedB2 = decodeShareLink(linkB2!.slice(linkB2!.indexOf("#/share/") + 8));
    expect([...decodedB2.invite]).toEqual([...tokenB2]);

    // Pre-enqueue timeout (e.g., command never reaches remote.command) throws TimeoutError, not Uncertain.
    const unsent = commandWithin(() => new Promise<never>(() => {}), {
      ms: COMMAND_TIMEOUT_MS,
      remote: bh.remote,
    }).catch((e) => e);
    await clock.advance(COMMAND_TIMEOUT_MS);
    const unsentErr = await unsent;
    expect(unsentErr instanceof TimeoutError).toBe(true);
    expect(unsentErr instanceof Uncertain).toBe(false);
    sharing.attach(undefined);
  } finally {
    clock.restore();
  }
});

test("NativeGuest separates upload from submit, never sends after upload timeout, and consumes draft on late send acceptance", async () => {
  const clock = installFakeClock();
  const origStateOpen = State.open;
  let guest: NativeGuest | undefined;
  try {
    const shared = create(SharedSchema, {
      id: new Uint8Array([1, 2, 3, 4]),
      share: new Uint8Array([5]),
      reach: { network: new Uint8Array(32).fill(1), nodeKey: new Uint8Array(32).fill(2) },
      grant: { title: "Shared build", sharer: "sam", level: ShareLevel.MANAGE, expiresMs: 0n },
    });
    const sid = shareId(shared.id);
    const bh = createBlackholeRemote({
      mode: "blackhole",
      collections: {
        [`share/${sid}`]: [
          {
            id: "session",
            data: toBinary(
              SharedSessionSchema,
              create(SharedSessionSchema, {
                title: "Shared build",
                sharer: "sam",
                level: ShareLevel.MANAGE,
                expiresMs: 0n,
                running: true,
                ownTurn: true,
              }),
            ),
          },
        ],
      },
    });
    State.open = (async () =>
      ({
        guest: () => bh.remote,
        close: async () => {},
      }) as never) as typeof State.open;

    guest = new NativeGuest(shared, {
      keypair: { publicKey: new Uint8Array(32).fill(3) } as never,
    });
    await clock.advance(0);
    expect(guest.connected).toBe(true);

    // 1) Attachment upload times out before send, then upload resolves late:
    //    must produce ZERO session.send calls and preserve draft for retry.
    let draft = "message with attachment";
    let draftVersion = 1;
    const submittedV1 = draftVersion;
    const fakeFile = new File([new Uint8Array([1, 2, 3, 4])], "note.txt", { type: "text/plain" });
    const uploadAttempt = guest
      .send(draft, false, [fakeFile], [], {
        uploadTimeoutMs: 500,
        onAccepted: () => {
          if (draftVersion === submittedV1) draft = "";
        },
      })
      .catch((e) => e);
    await clock.advance(0);
    expect(guest.uploading).toBe(true);
    const uploadCalls = bh.calls.filter((c) => c.kind === "writeBlob");
    expect(uploadCalls.length).toBe(1);
    expect(bh.calls.filter((c) => c.name === "session.send").length).toBe(0);

    await clock.advance(500);
    const uploadErr = await uploadAttempt;
    expect(uploadErr instanceof TimeoutError).toBe(true);
    expect(guest.uploading).toBe(false);
    expect(guest.state.get("send")).toBeUndefined();
    expect(draft).toBe("message with attachment");

    // Hung upload resolves AFTER timeout -> still ZERO session.send calls!
    uploadCalls[0]!.resolve("blob-late-1");
    await clock.advance(0);
    expect(bh.calls.filter((c) => c.name === "session.send").length).toBe(0);
    expect(draft).toBe("message with attachment");

    // 2) Submitted send times out to Uncertain with REAL wire ID, then late acceptance arrives:
    //    must send only once and consume the matching draft version.
    const submittedV2 = draftVersion;
    const sendAttempt = guest
      .send(draft, false, [], [], {
        onAccepted: () => {
          if (draftVersion === submittedV2) draft = "";
        },
      })
      .catch((e) => e);
    await clock.advance(0);
    const sendCalls = bh.calls.filter((c) => c.name === "session.send");
    expect(sendCalls.length).toBe(1);
    const sendWireId = sendCalls[0]!.id!;

    await clock.advance(COMMAND_TIMEOUT_MS);
    const sendErr = await sendAttempt;
    expect(sendErr instanceof Uncertain).toBe(true);
    expect([...(sendErr as Uncertain).id]).toEqual([...sendWireId]);
    expect(guest.state.get("send")?.phase).toBe("uncertain");
    expect(draft).toBe("message with attachment");

    // Late acceptance arrives -> tracker becomes accepted and consumes original draft once.
    sendCalls[0]!.resolve({ accepted: true, result: new Uint8Array() });
    await clock.advance(0);
    expect(guest.state.get("send")?.phase).toBe("accepted");
    expect(draft).toBe("");
    expect(bh.calls.filter((c) => c.name === "session.send").length).toBe(1);

    // 3) Reconciled check() queries the REAL wire ID and never wipes a newer edited draft.
    draft = "second draft";
    draftVersion = 2;
    const submittedV3 = draftVersion;
    const sendAttempt2 = guest
      .send(draft, false, [], [], {
        onAccepted: () => {
          if (draftVersion === submittedV3) draft = "";
        },
      })
      .catch((e) => e);
    await clock.advance(0);
    const secondSend = bh.calls.filter((c) => c.name === "session.send")[1]!;
    await clock.advance(COMMAND_TIMEOUT_MS);
    await sendAttempt2;
    // User edits draft while uncertain -> newer draft must NOT be cleared on check().
    draft = "third edited draft";
    draftVersion = 3;
    bh.setOutcome(secondSend.id!, { state: "accepted", epoch, digest });
    await guest.check("send");
    expect([...bh.outcomeQueries[bh.outcomeQueries.length - 1]!]).toEqual([...secondSend.id!]);
    expect(guest.state.get("send")?.phase).toBe("accepted");
    expect(draft).toBe("third edited draft");

    // 4) Guest stop/queue/answer forward signal and capture real wire ID.
    const stopP = guest.stop().catch((e) => e);
    await clock.advance(0);
    const stopCall = bh.calls.find((c) => c.name === "turn.cancel")!;
    await clock.advance(COMMAND_TIMEOUT_MS);
    const stopErr = await stopP;
    expect(stopErr instanceof Uncertain).toBe(true);
    expect([...(stopErr as Uncertain).id]).toEqual([...stopCall.id!]);
    expect(stopCall.aborted).toBe(true);
  } finally {
    guest?.close();
    State.open = origStateOpen;
    clock.restore();
  }
});
