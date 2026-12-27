import "./src/runtime/message-channel.ts";
import { Button } from "agentui/native";
import { cleanup, mount, Storage, signal, View } from "nsh";
import { NativeClient } from "./src/client/client.ts";
import type { NearbyNode } from "./src/client/nearby.ts";
import { NativeApp } from "./src/NativeApp.tsx";

class ProbeClient extends NativeClient {
  override async pairNearby(node: NearbyNode) {
    await Storage.setItem("nearby-choice", JSON.stringify(node));
  }
}
mount(() => {
  const client = new ProbeClient();
  cleanup(() => void client.close());
  // A headless app has no on-screen keyboard: this stands in for its height.
  const keyboard = signal(0);
  return (
    <View class="flex-1 min-h-0">
      <NativeApp client={client} keyboard={keyboard} />
      <Button onPress={() => keyboard.set(keyboard() ? 0 : 300)}>Turn keyboard</Button>
    </View>
  );
});
