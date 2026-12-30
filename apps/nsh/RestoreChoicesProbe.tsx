import "./src/runtime/message-channel.ts";
import { memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { cleanup, mount, Storage } from "nsh";
import { NativeClient } from "./src/client/client.ts";
import { isPhone } from "./src/client/device-os.ts";
import { managedNode } from "./src/managed-node.ts";
import { NativeApp } from "./src/NativeApp.tsx";

mount(() => {
  const store = memoryDeviceStore();
  let reads = 0;
  store.load = async () => {
    await Storage.setItem("reads", String(++reads));
    throw new Error("Unreadable pairing");
  };
  store.clear = () => Storage.setItem("cleared", "yes");
  const client = new NativeClient(store);
  const restore = client.restore.bind(client);
  client.restore = (options) => {
    if (!options?.pendingOnly) void Storage.setItem("restore-base", String(reads));
    return restore(options);
  };
  const network = isPhone()
    ? undefined
    : managedNode(client, {
        exists: async () => true,
        start: async () => {
          await Storage.setItem("started", "yes");
          return new Promise<string>(() => {});
        },
        stop: async () => {},
        status: async () => "running",
      });
  if (!network) {
    void client.restore();
    cleanup(() => void client.close());
  }
  return <NativeApp network={network} client={client} />;
});
