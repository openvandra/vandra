import { create, toBinary } from "@bufbuild/protobuf";
import { memoryStore, State, storeConformance } from "@openvandra/keywire/state";
import { AppCommands, decodeSession, SessionSchema } from "@vandra/app";
import { AgentTurn, Button } from "agentui/native";
import { mount, Storage, Text } from "nsh";
import { check, cryptoProbes } from "./crypto.ts";

import { snapshotStore } from "./store.ts";

const probes: Record<string, () => Promise<void>> = {
  ...cryptoProbes,
  ...storeConformance(snapshotStore),
  async workspace() {
    const data = toBinary(
      SessionSchema,
      create(SessionSchema, { id: "synthetic-session", title: "Spike" }),
    );
    check(decodeSession(data).id === "synthetic-session", "protobuf round trip");
    check(
      typeof AppCommands === "function" &&
        typeof AgentTurn === "function" &&
        typeof Button === "function",
      "package exports",
    );
  },
  async state() {
    const state = await State.open({ collections: [], store: memoryStore() });
    await state.close();
  },
  async snapshotLimit() {
    const store = await snapshotStore("limit");
    const row = {
      id: "x",
      data: new Uint8Array([42]),
      deleted: false,
      stamp: { timeMs: 1, counter: 0, writer: new Uint8Array(32) },
    };
    await store.write([{ collection: "a", put: row }]);
    let rejected = false;
    try {
      await store.write([
        { collection: "a", put: { ...row, data: new Uint8Array(256 * 1024 + 1) } },
      ]);
    } catch {
      rejected = true;
    }
    check(rejected, "oversized snapshot accepted");
    check((await store.load("a", 1, 2))[0].data[0] === 42, "failed write replaced snapshot");
    await store.close();
  },
  async storage() {
    await Storage.setItem("synthetic", JSON.stringify({ data: [0, 128, 255] }));
    check(
      JSON.parse((await Storage.getItem("synthetic"))!).data[2] === 255,
      "string storage round trip",
    );
    await Storage.removeItem("synthetic");
    check((await Storage.getItem("synthetic")) === null, "storage removal");
  },
};
async function run() {
  for (const [name, probe] of Object.entries(probes)) {
    try {
      await probe();
      await Storage.setItem(name, "pass");
    } catch (error) {
      await Storage.setItem(name, String(error));
    }
  }
  await Storage.setItem("done", "true");
}
mount(() => <Text>Runtime feasibility probe</Text>);
void run();
