import "./src/runtime/message-channel.ts";
import "./src/fixture-network.ts";
import { memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { mount, Storage } from "nsh";
import first from "./.nsh/node.json";
import second from "./.nsh/node2.json";
import { NativeClient } from "./src/client/client.ts";
import { NetworkShell } from "./src/NetworkShell.tsx";

const stores = new Map<string, ReturnType<typeof memoryDeviceStore>>();
mount(() => {
  void Storage.setItem("invites", JSON.stringify([first.invite, second.invite]));
  return (
    <NetworkShell
      createClient={(account) => {
        let store = stores.get(account);
        if (!store) {
          store = memoryDeviceStore();
          stores.set(account, store);
        }
        const client = new NativeClient(store);
        client.watch((state) => {
          void Storage.setItem(
            "client",
            JSON.stringify(state, (_key, value) =>
              typeof value === "bigint" ? value.toString() : value,
            ),
          );
        });
        return client;
      }}
    />
  );
});
