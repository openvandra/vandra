import { create } from "@bufbuild/protobuf";
import { memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { SessionSchema, SessionState } from "@vandra/app";
import { Button } from "agentui/native";
import { mount, Storage, View } from "nsh";
import { NativeClient } from "./src/client/client.ts";
import { NativeApp } from "./src/NativeApp.tsx";

mount(() => {
  const client = new NativeClient(memoryDeviceStore());
  const listeners = new Set<Parameters<NativeClient["watch"]>[0]>();
  const publish = () => {
    for (const fn of listeners) fn(client.snapshot);
  };
  Object.assign(client.snapshot, {
    phase: "paired",
    connected: true,
    networkId: "paired-net",
    networkName: "PairedNet",
    nodeId: "node-a",
    nodeName: "Node A",
    nodeOS: "linux",
    sessionsReady: true,
    sessions: [create(SessionSchema, { id: "s-a", title: "Session A", state: SessionState.IDLE })],
    topology: [
      { id: "node-a", name: "Node A", os: "linux", connection: "connected" },
      { id: "node-b", name: "Node B", os: "linux", connection: "connected" },
    ],
  });
  client.watch = (fn) => {
    listeners.add(fn);
    fn(client.snapshot);
    return () => {
      listeners.delete(fn);
    };
  };
  client.selectNode = async (id: string) => {
    client.snapshot = {
      ...client.snapshot,
      nodeId: id,
      nodeName: id === "node-b" ? "Node B" : "Node A",
      selected: "",
    };
    publish();
    await Storage.setItem("paired-node", id);
  };
  void Storage.setItem("paired-mounted", "yes");
  return (
    <View class="flex-1">
      <Button testID="switch-b" onPress={() => void client.selectNode("node-b")}>
        Switch B
      </Button>
      <NativeApp client={client} />
    </View>
  );
});
