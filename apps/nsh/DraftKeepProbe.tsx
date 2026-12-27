import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import { memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { AgentSchema, SessionSchema } from "@vandra/app";
import { mount, Storage } from "nsh";
import { NativeClient, type Snapshot } from "./src/client/client.ts";
import { Drafts } from "./src/client/drafts.ts";
import { managedNode } from "./src/managed-node.ts";
import { NetworkShell } from "./src/NetworkShell.tsx";

// A device's saved Networks, each with its drafts: "network" is the id of the
// first, "refuse-empty"
// makes taking the drafts off the device fail once, and "refuse-forget" deleting
// the pairing.
// "written-since" writes in the box's draft while its message is on its way, as
// the same conversation shown again would.
class ProbeDrafts extends Drafts {
  last = "";
  override keep(...args: Parameters<Drafts["keep"]>) {
    this.last = args[0];
    super.keep(...args);
  }
}
class ProbeClient extends NativeClient {
  #seen = new Set<(value: Snapshot) => void>();
  constructor(readonly account: string) {
    const key = `native-drafts:${account}`;
    const store = memoryDeviceStore();
    const clear = store.clear.bind(store);
    store.clear = async () => {
      if ((await Storage.getItem("refuse-forget")) === "yes") {
        await Storage.setItem("refuse-forget", "done");
        throw new Error("Synthetic keychain failure");
      }
      await clear();
    };
    super(
      store,
      new ProbeDrafts({
        read: () => Storage.getItem(key),
        write: async (value) => {
          if (value === "[]" && (await Storage.getItem("refuse-empty")) === "yes") {
            await Storage.setItem("refuse-empty", "done");
            throw new Error("Synthetic storage failure");
          }
          await Storage.setItem(key, value);
        },
      }),
    );
    this.creation.create = async () => "first";
  }
  #show(change: Partial<Snapshot>) {
    this.snapshot = { ...this.snapshot, ...change };
    for (const listener of this.#seen) listener(this.snapshot);
  }
  override watch(listener: (value: Snapshot) => void) {
    this.#seen.add(listener);
    const stop = super.watch(listener);
    return () => {
      this.#seen.delete(listener);
      stop();
    };
  }
  override async restore() {
    const first = (await Storage.getItem("network")) ?? "one";
    this.#show({
      phase: "paired",
      connected: true,
      networkId: this.account === "primary" ? first : "two",
      nodeId: "laptop",
      nodeName: "laptop",
      agents: [create(AgentSchema, { id: "fake", name: "Synthetic agent" })],
      sessions: [
        create(SessionSchema, { id: "first", title: "Synthetic first", cwd: "/synthetic" }),
      ],
    });
    await Storage.setItem("active-account", this.account);
  }
  override async resume() {}
  override open(id: string) {
    this.#show({ selected: id });
  }
  override async send(text: string) {
    await Storage.setItem("sent", text);
    if ((await Storage.getItem("written-since")) !== "yes") return;
    const drafts = this.drafts as ProbeDrafts;
    drafts.keep(drafts.last, [{ text: "Written since" }], new Map());
  }
  override async sendTo(_id: string, text: string) {
    await this.send(text);
  }
}
mount(() => {
  const network = managedNode(
    undefined,
    {
      exists: async () => false,
      start: async () => "",
      stop: async () => {},
      status: async () => "running",
    },
    { probe: async () => undefined },
  );
  return <NetworkShell network={network} createClient={(account) => new ProbeClient(account)} />;
});
