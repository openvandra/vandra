import "./src/runtime/message-channel.ts";
import type { DeviceStore, StoredDevice } from "@openvandra/keywire/nodekit";
import { Button } from "agentui/native";
import { cleanup, mount, Storage, View } from "nsh";
import { Window } from "nsh/desktop";
import { NativeClient } from "./src/client/client.ts";
import { generateIdentity } from "./src/client/pair.ts";
import { NativeApp } from "./src/NativeApp.tsx";

mount(() => {
  let held: StoredDevice | undefined;
  let delayed = false;
  let writes = 0;
  let clears = 0;
  let interrupt: (() => void) | undefined;
  const restart = Storage.getItem("pending").then(async (pending) => {
    delayed = pending === "delayed";
    if (pending === "yes" || delayed) {
      held = {
        sealed: await generateIdentity(),
        network: new Uint8Array(32).fill(1),
        node: new Uint8Array(32).fill(2),
        url: "ws://127.0.0.1:7878/ws",
      };
    }
  });
  const store: DeviceStore = {
    async load() {
      await restart;
      return held && { device: held, records: [] };
    },
    async save(device) {
      const reuse = held?.sealed === device.sealed;
      held = device;
      writes++;
      await Storage.setItem("pending", "yes");
      await Storage.setItem("write", JSON.stringify({ writes, reuse, node: device.node[0] }));
      // Stop before opening any socket, including on a deliberate retry.
      if (delayed || (!reuse && !clears)) {
        await new Promise<void>((resolve) => {
          interrupt = resolve;
        });
      }
      throw new Error("Synthetic interruption before admission");
    },
    async saveRecords() {},
    async clear() {
      held = undefined;
      await Storage.setItem("pending", "no");
      await Storage.setItem("clears", String(++clears));
    },
  };
  const client = new NativeClient(store);
  const cancel = client.cancelPairing.bind(client);
  client.cancelPairing = () => {
    cancel();
    if (!delayed) interrupt?.();
  };
  client.pair = (input) =>
    client.pairLocal({
      network: "01".repeat(32),
      key: (input.endsWith("other") ? "03" : "02").repeat(32),
      name: "Example",
      networkName: "Sample",
      address: "127.0.0.1:7878",
      password: false,
    });
  void client.restore().then(() => Storage.setItem("restored", "yes"));
  cleanup(() => {
    interrupt?.();
    void client.close();
  });
  return (
    <Window id="main" title="Pairing">
      <View class="flex-1">
        <NativeApp client={client} persistent />
        <Button
          testID="finish-retry"
          onPress={async () => {
            if (!held) return;
            held = { ...held, sealed: await generateIdentity() };
            interrupt?.();
          }}
        >
          Finish retry
        </Button>
        <Button
          testID="schedule-replacement"
          onPress={() => {
            setTimeout(async () => {
              if (!held) return;
              held = { ...held, sealed: await generateIdentity() };
              await client.ensureClearForOwned(false).catch(() => {});
              await Storage.setItem("replaced", "yes");
            }, 2000);
          }}
        >
          Replace identity
        </Button>
      </View>
    </Window>
  );
});
