import "./src/runtime/message-channel.ts";
import { Button } from "agentui/native";
import { cleanup, effect, mount, Storage, View } from "nsh";
import { LanDiscovery } from "vandra-mobile";
import { NativeClient } from "./src/client/client.ts";
import { managedNode } from "./src/managed-node.ts";
import { NativeApp } from "./src/NativeApp.tsx";

mount(() => {
  const client = new NativeClient();
  const fetch = globalThis.fetch;
  const scan = LanDiscovery.scan;
  Object.assign(LanDiscovery, { scan: async () => "[]" });
  let starts = 0;
  let connections = 0;
  let stops = 0;
  let release = () => {};
  globalThis.fetch = async () => {
    await Storage.setItem("probed", "yes");
    if ((await Storage.getItem("mode")) === "absent") throw new Error("Connection refused");
    await new Promise<void>((resolve) => {
      release = resolve;
    });
    return new Response(
      JSON.stringify({
        vandra: "node",
        node: { key: "12".repeat(32), network: "34".repeat(32), name: "Example" },
      }),
    );
  };
  cleanup(() => {
    globalThis.fetch = fetch;
    Object.assign(LanDiscovery, { scan });
    release();
  });
  client.connectOwned = async () => {
    await Storage.setItem("connections", String(++connections));
    throw new Error("Synthetic connection failure");
  };
  const network = managedNode(client, {
    exists: async () => starts > 0,
    start: async () => {
      await Storage.setItem("starts", String(++starts));
      return "synthetic-key";
    },
    stop: async () => {
      await Storage.setItem("stops", String(++stops));
    },
    status: async () => "running",
  });
  effect(() => {
    const state = { busy: network.busy(), exists: network.exists(), owned: network.owned() };
    void Storage.setItem("state", JSON.stringify(state));
  });
  const reattach = async () => {
    await network.attach(undefined);
    await network.attach(client).catch(() => {});
    await Storage.setItem("attached", "yes");
  };
  return (
    <View class="flex-1">
      <Button testID="release" onPress={() => release()}>
        Finish probe
      </Button>
      <Button testID="reattach" onPress={() => void reattach()}>
        Reattach
      </Button>
      <NativeApp client={client} network={network} />
    </View>
  );
});
