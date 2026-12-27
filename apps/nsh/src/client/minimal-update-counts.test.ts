import { create, toBinary } from "@bufbuild/protobuf";
import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { State } from "@openvandra/keywire/state";
import { SESSIONS, SessionSchema, SessionUsageSchema, USAGE, usageId } from "@vandra/app";
import { expect, test } from "nsh/test";
import { SyntheticNetwork } from "../synthetic-network.ts";
import { NativeClient } from "./client.ts";
import { DESKTOP_ACTIVE_GRACE_MS } from "./node-store.ts";
import { toldOn } from "./told-mirror.ts";

interface CountReport {
  switchReconnects: number;
  switchListDecodes: number;
  switchBackListDecodes: number;
  c1aRowNotifies: number;
  c1aOtherRowNotifies: number;
  c1aGroupNotifies: number;
  c1aRecomputeSessions: number;
  c1bRowNotifies: number;
  c1bGroupNotifies: number;
  c1bRecomputeSessions: number;
  c1cDecodes: number;
  c1cRowNotifies: number;
  c2aRttNotifies: number;
  c2aUnrelatedHomeRecomputes: number;
  c2aListNotifies: number;
  c2bRttNotifies: number;
  c3UsageRowNotifies: number;
  c3RecomputeSessions: number;
  c3RecomputeProjects: number;
  c3UnrelatedRowNotifies: number;
  c4aOtherConnNotifies: number;
  c4aFocusedSessionNotifies: number;
  c4aFocusedHomeRecomputes: number;
  c4bFocusedConnNotifies: number;
  c4bFocusedSessionNotifies: number;
  c4bFocusedSessionsKept: number;
}

async function runDualScaleAudit(
  focusedSessions: number,
  focusedProjects: number,
): Promise<CountReport> {
  const openState = State.open;
  const openKept = KeptDevice.open;
  const network = new SyntheticNetwork([
    { sessions: focusedSessions, projects: focusedProjects, running: 4 },
    { sessions: 120, projects: 12, running: 2 },
    { sessions: 60, projects: 6, running: 1 },
    { sessions: 60, projects: 6, running: 1 },
    { sessions: 60, projects: 6, running: 0 },
  ]);
  network.install(State, KeptDevice);
  // Desktop 60 s grace retains active collections across switches (nsh test defaults platform.os to ios).
  const client = new NativeClient(memoryDeviceStore(), undefined, {
    activeGraceMs: DESKTOP_ACTIVE_GRACE_MS,
  });

  try {
    await client.restore();
    // Wait until all 5 machines' resident base collections and node 0's active usage are synced.
    for (let i = 0; i < 400; i++) {
      const net = client.network;
      if (
        net &&
        client.snapshot.connected &&
        net.node(network.nodes[0]!.key)?.sessions.size === focusedSessions &&
        net.node(network.nodes[0]!.key)?.activeCollections?.usage.size === focusedSessions &&
        net.node(network.nodes[1]!.key)?.sessions.size === 120
      ) {
        break;
      }
      await toldOn();
    }

    const net = client.network!;
    const node0 = net.node(network.nodes[0]!.key)!;
    const node1 = net.node(network.nodes[1]!.key)!;
    await Promise.all([
      node0.sessions.settled(),
      node0.projects.settled(),
      node0.activeCollections!.usage.settled(),
      node1.sessions.settled(),
      node1.projects.settled(),
    ]);
    await toldOn();
    expect(node0.sessions.size).toBe(focusedSessions);
    expect(node1.sessions.size).toBe(120);

    // Warm both nodes' HomeIndex (as HomePage does once viewed).
    const home0 = node0.home();
    node1.home();

    // --- Switch A -> B -> A: 0 reconnects, 0 list re-decodes ---
    const connectedBefore = network.connected;
    const decodesBefore =
      node0.sessions.decodeCount +
      node0.projects.decodeCount +
      node1.sessions.decodeCount +
      node1.projects.decodeCount;
    await client.selectNode(node1.key);
    await toldOn();
    const switchListDecodes =
      node0.sessions.decodeCount +
      node0.projects.decodeCount +
      node1.sessions.decodeCount +
      node1.projects.decodeCount -
      decodesBefore;

    const decodesBeforeBack =
      node0.sessions.decodeCount +
      node0.projects.decodeCount +
      node1.sessions.decodeCount +
      node1.projects.decodeCount;
    await client.selectNode(node0.key);
    await toldOn();
    const switchBackListDecodes =
      node0.sessions.decodeCount +
      node0.projects.decodeCount +
      node1.sessions.decodeCount +
      node1.projects.decodeCount -
      decodesBeforeBack;
    const switchReconnects = network.connected - connectedBefore;

    // Pick a pressing session (index 0, running) and a non-modified neighbor (index 1).
    const targetSession = node0.sessions.list.find((s) => s.id.endsWith("000000"))!;
    const otherSession = node0.sessions.list.find((s) => s.id.endsWith("000001"))!;
    expect(targetSession).toBeDefined();
    expect(otherSession).toBeDefined();

    // --- C1a: Change 1 session title without changing rank/group/running ---
    let c1aRowNotifies = 0;
    let c1aOtherRowNotifies = 0;
    const uRowTarget = node0.sessions.watchRow(targetSession.id, () => {
      c1aRowNotifies++;
    });
    const uRowOther = node0.sessions.watchRow(otherSession.id, () => {
      c1aOtherRowNotifies++;
    });
    const gBefore1a = home0.groupNotifyCount;
    const rsBefore1a = home0.recomputeSessionCount;
    const updated1a = create(SessionSchema, { ...targetSession, title: "Updated title C1a" });
    const bytes1a = toBinary(SessionSchema, updated1a);
    network.nodes[0]!.put(SESSIONS, targetSession.id, bytes1a);
    await node0.sessions.settled();
    const c1aGroupNotifies = home0.groupNotifyCount - gBefore1a;
    const c1aRecomputeSessions = home0.recomputeSessionCount - rsBefore1a;
    uRowTarget();
    uRowOther();

    // --- C1c: Re-deliver exact same bytes (idempotent) -> 0 decodes, 0 notifies ---
    let c1cRowNotifies = 0;
    const uRow1c = node0.sessions.watchRow(targetSession.id, () => {
      c1cRowNotifies++;
    });
    const dBefore1c = node0.sessions.decodeCount;
    network.nodes[0]!.put(SESSIONS, targetSession.id, bytes1a);
    await toldOn();
    await toldOn();
    const c1cDecodes = node0.sessions.decodeCount - dBefore1c;
    uRow1c();

    // --- C1b: Move a lower-ranked pressing session (index 3) to the top via newer createdMs ---
    const bottomPressing = node0.sessions.list.find((s) => s.id.endsWith("000003"))!;
    let c1bRowNotifies = 0;
    const uRow1b = node0.sessions.watchRow(bottomPressing.id, () => {
      c1bRowNotifies++;
    });
    const gBefore1b = home0.groupNotifyCount;
    const rsBefore1b = home0.recomputeSessionCount;
    const bumped = create(SessionSchema, {
      ...bottomPressing,
      createdMs: BigInt(Date.now() + 60_000),
      activeMs: BigInt(Date.now() + 60_000),
    });
    network.nodes[0]!.put(SESSIONS, bottomPressing.id, toBinary(SessionSchema, bumped));
    await node0.sessions.settled();
    const c1bGroupNotifies = home0.groupNotifyCount - gBefore1b;
    const c1bRecomputeSessions = home0.recomputeSessionCount - rsBefore1b;
    uRow1b();

    // --- C2a / C2b: RTT change and duplicate RTT ---
    let c2aRttNotifies = 0;
    let c2aListNotifies = 0;
    const uRtt = node0.connection.watchField("rtt", () => {
      c2aRttNotifies++;
    });
    const uList2a = node0.sessions.watchList(() => {
      c2aListNotifies++;
    });
    const rsBefore2a = home0.recomputeSessionCount + home0.recomputeProjectCount;
    node0.connection.set({ rtt: 42 });
    const c2aUnrelatedHomeRecomputes =
      home0.recomputeSessionCount + home0.recomputeProjectCount - rsBefore2a;

    const rttBefore2b = c2aRttNotifies;
    node0.connection.set({ rtt: 42 });
    const c2bRttNotifies = c2aRttNotifies - rttBefore2b;
    uRtt();
    uList2a();

    // --- C3: Single session usage update ---
    const targetUsageKey = usageId(targetSession.agent, targetSession.native);
    let c3UsageRowNotifies = 0;
    let c3UnrelatedRowNotifies = 0;
    const uUsage = node0.activeCollections!.usage.watchRow(targetUsageKey, () => {
      c3UsageRowNotifies++;
    });
    const uHomeOther = home0.watchRow(otherSession.id, () => {
      c3UnrelatedRowNotifies++;
    });
    const rsBefore3 = home0.recomputeSessionCount;
    const rpBefore3 = home0.recomputeProjectCount;
    network.nodes[0]!.put(
      USAGE,
      targetUsageKey,
      toBinary(
        SessionUsageSchema,
        create(SessionUsageSchema, {
          agent: targetSession.agent,
          native: targetSession.native,
          cwd: targetSession.cwd,
          updatedMs: targetSession.activeMs,
          models: [{ model: "synthetic-model", requests: 15n, cost: 9.99 }],
        }),
      ),
    );
    await node0.activeCollections!.usage.settled();
    const c3RecomputeSessions = home0.recomputeSessionCount - rsBefore3;
    const c3RecomputeProjects = home0.recomputeProjectCount - rpBefore3;
    uUsage();
    uHomeOther();

    // --- C4a: Non-focused node disconnects ---
    let c4aOtherConnNotifies = 0;
    let c4aFocusedSessionNotifies = 0;
    const uOtherConn = node1.connection.watchField("connected", () => {
      c4aOtherConnNotifies++;
    });
    const uFocusSess = node0.sessions.watchList(() => {
      c4aFocusedSessionNotifies++;
    });
    const rsBefore4a = home0.recomputeSessionCount + home0.recomputeProjectCount;
    node1.connection.setRemoteState("waiting");
    const c4aFocusedHomeRecomputes =
      home0.recomputeSessionCount + home0.recomputeProjectCount - rsBefore4a;
    uOtherConn();
    uFocusSess();

    // --- C4b: Focused node disconnects (keeps all resident rows intact) ---
    let c4bFocusedConnNotifies = 0;
    let c4bFocusedSessionNotifies = 0;
    const uFocusConn = node0.connection.watchField("connected", () => {
      c4bFocusedConnNotifies++;
    });
    const uFocusSess4b = node0.sessions.watchList(() => {
      c4bFocusedSessionNotifies++;
    });
    node0.connection.setRemoteState("waiting");
    const c4bFocusedSessionsKept = node0.sessions.size;
    uFocusConn();
    uFocusSess4b();

    return {
      switchReconnects,
      switchListDecodes,
      switchBackListDecodes,
      c1aRowNotifies,
      c1aOtherRowNotifies,
      c1aGroupNotifies,
      c1aRecomputeSessions,
      c1bRowNotifies,
      c1bGroupNotifies,
      c1bRecomputeSessions,
      c1cDecodes,
      c1cRowNotifies,
      c2aRttNotifies,
      c2aUnrelatedHomeRecomputes,
      c2aListNotifies,
      c2bRttNotifies,
      c3UsageRowNotifies,
      c3RecomputeSessions,
      c3RecomputeProjects,
      c3UnrelatedRowNotifies,
      c4aOtherConnNotifies,
      c4aFocusedSessionNotifies,
      c4aFocusedHomeRecomputes,
      c4bFocusedConnNotifies,
      c4bFocusedSessionNotifies,
      c4bFocusedSessionsKept,
    };
  } finally {
    await client.close();
    Object.assign(State, { open: openState });
    Object.assign(KeptDevice, { open: openKept });
  }
}

test("PRINCIPLE.md dual-scale O(1) update counts (200 vs 3,700 sessions): zero switch re-fetch/re-decode and zero unrelated updates", async () => {
  const small = await runDualScaleAudit(200, 20);
  const large = await runDualScaleAudit(3700, 300);

  console.log(`COUNT_AUDIT small=${JSON.stringify(small)}`);
  console.log(`COUNT_AUDIT large=${JSON.stringify(large)}`);

  // Switch invariants
  expect(small.switchReconnects).toBe(0);
  expect(large.switchReconnects).toBe(0);
  expect(small.switchListDecodes).toBe(0);
  expect(large.switchListDecodes).toBe(0);
  expect(small.switchBackListDecodes).toBe(0);
  expect(large.switchBackListDecodes).toBe(0);

  // C1a: single row content change, unchanged rank
  expect(large.c1aRowNotifies).toBe(1);
  expect(large.c1aOtherRowNotifies).toBe(0);
  expect(large.c1aGroupNotifies).toBe(0);
  expect(large.c1aRecomputeSessions).toBe(1);
  expect(large.c1aRowNotifies).toBe(small.c1aRowNotifies);
  expect(large.c1aRecomputeSessions).toBe(small.c1aRecomputeSessions);

  // C1b: single row rank move to top
  expect(large.c1bRowNotifies).toBe(1);
  expect(large.c1bGroupNotifies).toBe(1);
  expect(large.c1bRecomputeSessions).toBe(1);
  expect(large.c1bGroupNotifies).toBe(small.c1bGroupNotifies);

  // C1c: idempotent bytes -> 0 decodes, 0 notifies
  expect(large.c1cDecodes).toBe(0);
  expect(large.c1cRowNotifies).toBe(0);

  // C2a/C2b: rtt change and duplicate rtt
  expect(large.c2aRttNotifies).toBe(1);
  expect(large.c2aUnrelatedHomeRecomputes).toBe(0);
  expect(large.c2aListNotifies).toBe(0);
  expect(large.c2bRttNotifies).toBe(0);

  // C3: single usage update
  expect(large.c3UsageRowNotifies).toBe(1);
  expect(large.c3RecomputeSessions).toBe(1);
  expect(large.c3RecomputeProjects).toBeLessThanOrEqual(1);
  expect(large.c3UnrelatedRowNotifies).toBe(0);
  expect(large.c3RecomputeSessions).toBe(small.c3RecomputeSessions);

  // C4a/C4b: disconnect isolation
  expect(large.c4aOtherConnNotifies).toBe(1);
  expect(large.c4aFocusedSessionNotifies).toBe(0);
  expect(large.c4aFocusedHomeRecomputes).toBe(0);
  expect(large.c4bFocusedConnNotifies).toBe(1);
  expect(large.c4bFocusedSessionNotifies).toBe(0);
  expect(large.c4bFocusedSessionsKept).toBe(3700);
}, 120_000);
