import { create, toBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { API } from "@vandra/app";
import { expect, test } from "nsh/test";
import { bridgeFixture } from "../fixture-bridges.ts";
import { answering } from "../fixture-remote.ts";
import { NativeBridges } from "./bridges.ts";

const EnginesSchema = API.bridgeEngines.output;

test("bridge checks retain the source tuple and reconcile the Node's kept provider", async () => {
  const f = bridgeFixture();
  await f.client.load();
  const source = {
    node: "synthetic-node-resource",
    engine: "fake",
    engineProvider: "",
    name: "Synthetic own",
  };
  await f.client.open(source);
  expect(f.client.snapshot.phase).toBe("uncertain");
  await expect(f.client.open({ ...source, engineProvider: "local-provider" })).rejects.toThrow(
    "Check",
  );
  await f.client.check();
  expect(f.client.snapshot.provider).toBe("synthetic-bridge-1");
  expect(f.opened[0]).toBe(f.opened[1]);
  expect(f.kept.size).toBe(1);
  await f.client.open({ ...source, engineProvider: "local-provider" });
  expect(f.client.snapshot.provider).toBe("synthetic-bridge-2");
  await expect(f.client.open({ ...source, node: "unknown" })).rejects.toThrow("offered");
  f.refuse();
  await f.client.open(source);
  expect(f.client.snapshot.phase).toBe("rejected");
});

test("bridge catalogs are not capped below the authoritative facade", async () => {
  const remote = {
    ...answering(async () =>
      toBinary(
        EnginesSchema,
        create(EnginesSchema, {
          engines: Array.from({ length: 33 }, (_, i) => ({
            agent: `agent-${i}`,
            providers: Array.from({ length: 65 }, (_, j) => ({ id: `provider-${j}` })),
          })),
        }),
      ),
    ),
  } as unknown as Remote;
  const client = new NativeBridges();
  client.attach(remote, async () =>
    Array.from({ length: 17 }, (_, i) => ({
      id: `node-${i}`,
      name: `Synthetic ${i}`,
      remote,
    })),
  );
  await client.load();
  expect(client.snapshot.machines.length).toBe(17);
  expect(client.snapshot.machines[16].engines[32].providers.length).toBe(65);
  client.attach();
});
