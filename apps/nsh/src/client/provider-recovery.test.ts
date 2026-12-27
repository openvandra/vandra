import { KeptDevice } from "@openvandra/keywire/nodekit";
import { Failure, State, Uncertain } from "@openvandra/keywire/state";
import { PROVIDERS, ProviderKind } from "@vandra/app";
import { expect, test } from "nsh/test";
import { SyntheticNetwork } from "../synthetic-network.ts";
import { NativeClient } from "./client.ts";
import { hex } from "./outbox.ts";
import { machine, paired, resumed } from "./resume-machines.ts";
import { toldOn } from "./told-mirror.ts";

// Compare booleans only. Even a failing assertion shouldn't print a credential.
const fixture = () => ({
  id: "p",
  kind: ProviderKind.ACCOUNT,
  name: "Sample",
  dialects: [],
  models: {},
  local: false,
  noKey: false,
  secret: ["fixture", "credential"].join("-"),
});

test("an unnumbered save cannot move to a different Node or reuse a stale connection", async () => {
  const a = machine(1, {});
  const b = machine(2, {});
  const opened = await paired([a, b]);
  const { client, cluster } = opened;
  const recovery = () => client.snapshot.providerCommandActions?.get("p")?.get("save")?.recovery;
  try {
    let original = 0;
    Object.assign(client.network!.activeNode()!.remote, {
      command: async () => {
        original++;
        throw new Uncertain(new Uint8Array(), "Lost reply");
      },
    });
    await client.saveProvider(fixture()).catch(() => {});
    const old = recovery();
    expect(old?.status).toBe("no-id");
    await client.selectNode(hex(b.key));
    expect(!!recovery()).toBe(false);
    await expect(old!.retry()).rejects.toThrow();
    expect(old!.abandon()).toBe(false);
    await client.selectNode(hex(a.key));
    await resumed(opened);
    let fresh = 0;
    Object.assign(client.network!.activeNode()!.remote, {
      command: async () => {
        fresh++;
        return { accepted: true };
      },
    });
    await expect(old!.retry()).rejects.toThrow();
    const next = recovery()!;
    expect(next.status).toBe("no-id");
    await next.retry();
    await expect(next.retry()).rejects.toThrow();
    expect([original, fresh]).toEqual([1, 1]);
    expect(!!recovery()).toBe(false);
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("old provider choices cannot survive Node removal, readmission or forgetting", async () => {
  const a = machine(1, {});
  const machines = [a, machine(2, {})];
  const { client, cluster } = await paired(machines);
  const recovery = () => client.snapshot.providerCommandActions?.get("p")?.get("save")?.recovery;
  let attempts = 0;
  const lose = async () => {
    Object.assign(client.network!.activeNode()!.remote, {
      command: async () => {
        attempts++;
        throw new Uncertain(new Uint8Array(), "No receipt");
      },
    });
    await client.saveProvider(fixture()).catch(() => {});
    expect(recovery()?.status).toBe("no-id");
    return recovery()!;
  };
  try {
    const first = await lose();
    machines.shift();
    cluster.roster();
    machines.unshift(a);
    cluster.roster();
    await client.selectNode(hex(a.key));
    expect(!!recovery()).toBe(false);
    const second = await lose();
    expect(first.abandon()).toBe(false);
    await expect(first.retry()).rejects.toThrow();
    await client.forget();
    expect(!!recovery()).toBe(false);
    expect(second.abandon()).toBe(false);
    await expect(second.retry()).rejects.toThrow();
    expect(attempts).toBe(2);
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("revocation removes provider recovery before disconnect finishes", async () => {
  const opened = await paired([machine(9, {})]);
  const { client, cluster } = opened;
  const open = KeptDevice.open;
  let revoke = () => {};
  try {
    Object.assign(KeptDevice, {
      open: async (...args: Parameters<typeof open>) =>
        Object.assign((await open(...args))!, {
          watch: (fn: (change: { standing: "revoked" }) => void) => {
            revoke = () => fn({ standing: "revoked" });
            return () => {};
          },
        }),
    });
    await resumed(opened);
    let attempts = 0;
    Object.assign(client.network!.activeNode()!.remote, {
      command: async () => {
        attempts++;
        throw new Uncertain(new Uint8Array(), "No receipt");
      },
    });
    await client.saveProvider(fixture()).catch(() => {});
    const choice = client.snapshot.providerCommandActions?.get("p")?.get("save")?.recovery;
    expect(choice?.status).toBe("no-id");
    revoke();
    expect(client.snapshot.providerCommandActions?.size).toBe(0);
    expect(choice!.abandon()).toBe(false);
    await expect(choice!.retry()).rejects.toThrow();
    expect(attempts).toBe(1);
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("a provider access denial discards the saved credential while the Node stays online", async () => {
  const state = State.open;
  const kept = KeptDevice.open;
  const net = new SyntheticNetwork([{ sessions: 1, projects: 1, running: 0 }]);
  net.install(State, KeptDevice);
  const client = new NativeClient();
  try {
    await client.restore();
    const node = client.network!.activeNode()!;
    const mirror = () => [...net.nodes[0]!.mirrors].find((m) => m.collection === PROVIDERS);
    for (let i = 0; i < 40 && !mirror(); i++) await toldOn();
    let attempts = 0;
    Object.assign(node.remote, {
      command: async () => {
        attempts++;
        throw new Uncertain(new Uint8Array(), "No receipt");
      },
    });
    await client.saveProvider(fixture()).catch(() => {});
    const choice = client.snapshot.providerCommandActions?.get("p")?.get("save")?.recovery;
    expect(choice?.status).toBe("no-id");
    Object.assign(mirror()!, { error: new Failure("permission_denied", "Lost access") });
    node.checkAccess();
    expect(client.snapshot.connected).toBe(true);
    expect(client.snapshot.providerCommandActions?.size).toBe(0);
    expect(choice!.abandon()).toBe(false);
    await expect(choice!.retry()).rejects.toThrow();
    await expect(client.saveProvider(fixture())).rejects.toThrow();
    expect(attempts).toBe(1);
  } finally {
    await client.close();
    Object.assign(State, { open: state });
    Object.assign(KeptDevice, { open: kept });
  }
});

test("provider save errors and reconciliation never expose submitted credentials", async () => {
  const { client, cluster } = await paired([machine(9, {})]);
  const input = fixture();
  const containsSecret = (value: unknown) => String(value).includes(input.secret);
  let exposed = false;
  const stop = client.watch((s) => {
    const states = [s.providerCommands.get("p"), s.providerCommandActions?.get("p")?.get("save")];
    exposed ||= containsSecret(JSON.stringify(states));
  });
  try {
    let refuse = false;
    Object.assign(client.network!.activeNode()!.remote, {
      command: async () => {
        throw new Uncertain(Uint8Array.of(7), input.secret);
      },
      outcome: async () => {
        if (!refuse) throw new Error(input.secret);
        return { state: "rejected", code: "denied", message: input.secret };
      },
    });
    const failed = await client.saveProvider(input).catch((e) => e);
    expect(failed instanceof Uncertain).toBe(true);
    expect(containsSecret(failed)).toBe(false);
    const choice = client.snapshot.providerCommandActions?.get("p")?.get("save")?.recovery;
    expect(choice?.status).toBe("unchecked");
    expect(containsSecret(await choice!.check().catch((e) => e))).toBe(false);
    refuse = true;
    expect(containsSecret(await choice!.check().catch((e) => e))).toBe(false);
    expect(client.snapshot.providerCommands.get("p")?.phase).toBe("rejected");
    expect(exposed).toBe(false);
    await expect(choice!.retry()).rejects.toThrow();
  } finally {
    stop();
    await client.close();
    cluster.restore();
  }
});
