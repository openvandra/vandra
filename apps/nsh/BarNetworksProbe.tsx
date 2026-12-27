import "./src/runtime/message-channel.ts";
import { memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { mount } from "nsh";
import { NativeClient, type Snapshot } from "./src/client/client.ts";
import { NetworkShell } from "./src/NetworkShell.tsx";

// The first Network is open; another is restored for a while before it is.
class ProbeClient extends NativeClient {
  #watching = new Set<(value: Snapshot) => void>();
  constructor(readonly account: string) {
    super(memoryDeviceStore());
    this.snapshot = {
      ...this.snapshot,
      phase: account === "primary" ? "paired" : "restoring",
    };
  }
  override watch(fn: (value: Snapshot) => void) {
    this.#watching.add(fn);
    const stop = super.watch(fn);
    return () => {
      this.#watching.delete(fn);
      stop();
    };
  }
  override async restore() {
    if (this.snapshot.phase === "paired") return;
    await new Promise((done) => setTimeout(done, 2000));
    this.snapshot = { ...this.snapshot, phase: "paired" };
    for (const fn of this.#watching) fn(this.snapshot);
  }
}
mount(() => <NetworkShell createClient={(account) => new ProbeClient(account)} />);
