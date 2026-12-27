import "./src/runtime/message-channel.ts";
import { memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { mount, Storage } from "nsh";
import { NativeClient } from "./src/client/client.ts";
import { NetworkShell } from "./src/NetworkShell.tsx";

const stores = new Map<string, ReturnType<typeof memoryDeviceStore>>();
class ProbeClient extends NativeClient {
  constructor(readonly account: string) {
    let store = stores.get(account);
    if (!store) {
      store = memoryDeviceStore();
      stores.set(account, store);
    }
    super(store);
    this.snapshot = { ...this.snapshot, phase: "paired" };
    void Storage.setItem("active-account", account);
  }
  #seen = new Set<Parameters<NativeClient["watch"]>[0]>();
  override watch(fn: Parameters<NativeClient["watch"]>[0]) {
    this.#seen.add(fn);
    const stop = super.watch(fn);
    return () => {
      this.#seen.delete(fn);
      stop();
    };
  }
  override async pair() {
    this.snapshot = { ...this.snapshot, phase: "paired" };
    for (const fn of this.#seen) fn(this.snapshot);
  }
  override async restore() {}
  override async close() {
    await super.close();
    await Storage.setItem("closed-account", this.account);
  }
}
mount(() => <NetworkShell createClient={(account) => new ProbeClient(account)} />);
