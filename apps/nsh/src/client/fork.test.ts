import { create, fromBinary } from "@bufbuild/protobuf";
import { Uncertain } from "@openvandra/keywire/state";
import { AgentSchema, API, PastSessionSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { createBlackholeRemote, installFakeClock } from "./blackhole-remote.ts";
import { ForkCommands } from "./creation.ts";
import { ProjectClient } from "./projects.ts";
import { machine, paired, resumed } from "./resume-machines.ts";
import { COMMAND_TIMEOUT_MS } from "./timeout.ts";
import { toldOn } from "./told-mirror.ts";

for (const [accepted, interrupted] of [
  [false, false],
  [false, true],
  [true, true],
]) {
  test(`${interrupted ? "an interrupted" : "a completed"} outcome check consumes a late fork ${accepted ? "acceptance" : "rejection"} once`, async () => {
    const clock = installFakeClock();
    const wire = createBlackholeRemote();
    const commands = new ForkCommands(() => ({ remote: wire.remote, current: () => true }));
    const fork = () => commands.fork("node", "source", "reply", {});
    try {
      const lost = fork().catch((cause) => cause);
      await clock.advance(COMMAND_TIMEOUT_MS);
      expect((await lost) instanceof Uncertain).toBe(true);
      wire.hold("outcome");
      const checking = fork();
      expect(wire.calls[1]!.kind).toBe("outcome");
      wire.calls[0]!.resolve(accepted ? { accepted } : { accepted, message: "Fork refused" });
      await clock.advance(0);
      if (interrupted) wire.calls[1]!.reject(new Error("Lookup interrupted"));
      else wire.calls[1]!.resolve({ state: "pending", epoch: Uint8Array.of(1) });
      if (accepted) {
        expect(await checking).toBe(fromBinary(API.sessionCreate.input, wire.calls[0]!.data!).id);
      } else {
        await expect(checking).rejects.toThrow("Fork refused");
      }
      const fresh = fork();
      expect(wire.calls).toHaveLength(3);
      wire.calls[2]!.resolve({ accepted: true });
      expect(await fresh).toBe(fromBinary(API.sessionCreate.input, wire.calls[2]!.data!).id);
    } finally {
      clock.restore();
    }
  });
}

test("retrying a history fork collects a late acceptance only once", async () => {
  const clock = installFakeClock();
  const wire = createBlackholeRemote();
  const projects = new ProjectClient();
  const past = create(PastSessionSchema, { id: "past" });
  try {
    projects.attach(wire.remote, "node");
    const first = projects.openPast(past, true).catch((cause) => cause);
    await clock.advance(COMMAND_TIMEOUT_MS);
    expect((await first) instanceof Uncertain).toBe(true);
    const original = wire.calls[0]!;
    const id = fromBinary(API.sessionCreate.input, original.data!).id;
    original.resolve({ accepted: true });
    await clock.advance(0);
    const collected = projects.openPast(past, true);
    expect(wire.calls).toHaveLength(1);
    expect(await collected).toBe(id);
    const fresh = projects.openPast(past, true);
    expect(wire.calls).toHaveLength(2);
    wire.calls[1]!.resolve({ accepted: true });
    expect(await fresh).not.toBe(id);
  } finally {
    projects.attach();
    clock.restore();
  }
});

for (const outcome of ["accepted", "missing", "late"]) {
  test(`a timed-out fork keeps its destination when the original command is ${outcome}`, async () => {
    const source = machine(1, { source: "Original" });
    source.said = ["reply"];
    const pair = await paired([source]);
    const { client, cluster } = pair;
    const connect = () => {
      const node = client.network!.activeNode()!;
      const wire = createBlackholeRemote();
      const { command, outcome, pendingCommands } = wire.remote;
      Object.assign(node.remote, { command, outcome, pendingCommands });
      Object.assign(node.activeCollections!.agents, {
        get: () => create(AgentSchema, { fork: true }),
      });
      return wire;
    };
    const fork = () => client.fork("reply");
    try {
      client.open("source");
      await toldOn();
      await toldOn();
      const first = connect();
      const clock = installFakeClock();
      try {
        const lost = fork().catch((cause) => cause);
        await clock.advance(COMMAND_TIMEOUT_MS);
        expect((await lost) instanceof Uncertain).toBe(true);
      } finally {
        clock.restore();
      }
      const original = first.calls[0]!;
      const destination = fromBinary(API.sessionCreate.input, original.data!).id;
      if (outcome === "late") {
        original.resolve({ accepted: true });
        await toldOn();
        const recovered = fork();
        expect(first.calls).toHaveLength(1);
        expect(await recovered).toBe(destination);
        return;
      }
      await resumed(pair);
      const next = connect();
      const epoch = Uint8Array.of(1);
      next.setOutcome(original.id!, { state: "pending", epoch });
      const check = fork().catch((cause) => cause);
      expect(next.calls).toHaveLength(0);
      expect(String(await check)).toContain("unconfirmed");
      if (outcome === "accepted") {
        next.setOutcome(original.id!, { state: "accepted", epoch, digest: Uint8Array.of(2) });
        expect(await fork()).toBe(destination);
        expect(next.calls).toHaveLength(0);
      } else {
        next.setOutcome(original.id!, { state: "unknown", epoch });
        await expect(fork()).rejects.toThrow("retry");
        expect(next.calls).toHaveLength(0);
        const retry = fork();
        await expect(fork()).rejects.toThrow("current fork");
        expect(next.calls).toHaveLength(1);
        expect(next.calls[0]!.data).toEqual(original.data);
        next.calls[0]!.resolve({ accepted: true });
        expect(await retry).toBe(destination);
      }
      expect(next.outcomeQueries).toEqual([original.id, original.id]);
      expect(first.calls).toHaveLength(1);
    } finally {
      await client.close();
      cluster.restore();
    }
  });
}
