import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { Failure, State } from "@openvandra/keywire/state";
import { AnswerPairingSchema, PAIRINGS, PairingSchema, scopedId } from "@vandra/app";
import { expect, test } from "nsh/test";
import { SyntheticNetwork } from "../synthetic-network.ts";
import { NativeClient } from "./client.ts";
import { toldOn } from "./told-mirror.ts";

const poll = () => new Promise<void>((resolve) => setTimeout(resolve, 180));

test("NativeClient mirrors pairings from background nodes and answers them on the owning node", async () => {
  const openState = State.open;
  const openKept = KeptDevice.open;
  const net = new SyntheticNetwork([
    { sessions: 1, projects: 1, running: 0 },
    { sessions: 1, projects: 1, running: 0 },
  ]);
  net.install(State, KeptDevice);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    const active = net.nodes[0]!;
    const background = net.nodes[1]!;
    for (let i = 0; i < 40 && client.snapshot.topology.length < 2; i++) await toldOn();
    expect(client.snapshot.nodeId).toBe(active.key);

    const calls: { node: string; name: string; id: string; allow: boolean }[] = [];
    for (const node of [active, background]) {
      const remote = client.remoteForNode(client.snapshot.networkId, node.key)!;
      remote.command = async (name, args) => {
        if (name === "pairing.answer") {
          const decoded = fromBinary(AnswerPairingSchema, args ?? new Uint8Array());
          calls.push({ node: node.key, name, id: decoded.id, allow: decoded.allow });
          return { accepted: true, result: new Uint8Array() };
        }
        return { accepted: false, code: "unexpected", message: "unexpected" };
      };
    }

    const pairing = create(PairingSchema, {
      id: "pair-bg-1",
      name: "Vandra NSH",
      code: "482910",
      startedMs: BigInt(Date.now()),
      expiresMs: BigInt(Date.now() + 120_000),
    });
    background.put(PAIRINGS, pairing.id, toBinary(PairingSchema, pairing));
    for (let i = 0; i < 40 && client.snapshot.pairings.length === 0; i++) await toldOn();

    expect(client.snapshot.pairings).toHaveLength(1);
    expect(client.snapshot.pairings[0]!.id).toBe(scopedId(background.key, pairing.id));
    expect(client.snapshot.pairings[0]!.node.key).toBe(background.key);
    expect(client.snapshot.pairings[0]!.row.code).toBe("482910");

    await client.answerPairing(background.key, pairing.id, true);
    expect(calls).toEqual([
      { node: background.key, name: "pairing.answer", id: pairing.id, allow: true },
    ]);
    // Active node stayed untouched.
    expect(client.snapshot.nodeId).toBe(active.key);

    // Answering a node that is not in the roster fails closed.
    await expect(client.answerPairing("missing-node", pairing.id, false)).rejects.toThrow(
      "no longer in the Network",
    );

    // Revoking PAIRINGS access on the background node immediately drops its rows.
    const mirror = [...background.mirrors].find((m) => m.collection === PAIRINGS)!;
    Object.assign(mirror, {
      error: new Failure("permission_denied", "Lost access"),
      synced: false,
    });
    await poll();
    expect(client.snapshot.pairings).toEqual([]);
  } finally {
    await client.close();
    Object.assign(State, { open: openState });
    Object.assign(KeptDevice, { open: openKept });
  }
});
