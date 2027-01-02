import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import { AgentSchema, PairingSchema, ProjectSchema, scopedId } from "@vandra/app";
import { mount, Storage } from "nsh";
import { NativeClient, type Snapshot } from "./src/client/client.ts";
import { storedDrafts } from "./src/draft-box.ts";
import { NativeApp } from "./src/NativeApp.tsx";

const agent = create(AgentSchema, {
  id: "fake",
  name: "Synthetic agent",
  models: [{ id: "", name: "Synthetic model" }],
  permissions: [{ id: "ask", label: "Ask first" }],
});

mount(() => {
  const client = new NativeClient(undefined, storedDrafts("pairing-approval"));
  const listeners = new Set<(state: Snapshot) => void>();
  const update = (next: Partial<Snapshot>) => {
    client.snapshot = { ...client.snapshot, ...next };
    for (const listener of listeners) listener(client.snapshot);
  };
  client.watch = (listener) => {
    listeners.add(listener);
    listener(client.snapshot);
    return () => {
      listeners.delete(listener);
    };
  };

  const pairing = create(PairingSchema, {
    id: "pair-android",
    name: "Vandra NSH",
    code: "482910",
    startedMs: BigInt(Date.now()),
    expiresMs: BigInt(Date.now() + 60_000),
  });

  Object.assign(client.snapshot, {
    phase: "paired",
    connected: true,
    networkId: "net-1",
    networkName: "Synthetic",
    sessionsReady: true,
    nodeId: "laptop",
    nodeName: "laptop",
    nodeOS: "macos",
    projects: [create(ProjectSchema, { path: "/laptop/app" })],
    agents: [agent],
    topology: [
      { id: "laptop", name: "laptop", os: "macos", connection: "connected" },
      { id: "server", name: "server", os: "linux", connection: "connected" },
    ],
    pairings: [
      {
        id: scopedId("server", pairing.id),
        node: { key: "server", name: "server", os: "linux" },
        row: pairing,
      },
    ],
  });

  client.answerPairing = async (nodeId, id, allow) => {
    await Storage.setItem("answered", JSON.stringify({ nodeId, id, allow }));
    update({ pairings: [] });
  };

  return <NativeApp client={client} />;
});
