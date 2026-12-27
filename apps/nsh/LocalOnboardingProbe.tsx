import "./src/runtime/message-channel.ts";
import type { DeviceStore, StoredDevice } from "@openvandra/keywire/nodekit";
import { cleanup, effect, mount, Storage, signal, View } from "nsh";
import { Button as BaseButton } from "nsh/base";
import { Window } from "nsh/desktop";
import { NativeClient } from "./src/client/client.ts";
import { type LocalNode, localNodeTarget } from "./src/client/local-node.ts";
import { generateIdentity } from "./src/client/pair.ts";
import { managedNode } from "./src/managed-node.ts";
import { NativeApp } from "./src/NativeApp.tsx";

const SYNTHETIC_LOCAL: LocalNode = {
  network: "ab".repeat(32),
  key: "cd".repeat(32),
  name: "Studio Mac",
  networkName: "Acme Network",
  address: "127.0.0.1:7878",
  password: false,
};

mount(() => {
  let held: { device: StoredDevice; records: Uint8Array[] } | undefined;
  let failLoad = false;
  const store: DeviceStore = {
    async load() {
      if (failLoad) throw new Error("Identity store unavailable");
      return held;
    },
    async save(device, records) {
      held = { device, records };
    },
    async saveRecords(records) {
      if (held) held = { ...held, records };
    },
    async clear() {
      held = undefined;
    },
  };

  const client = new NativeClient(store);
  const starts = signal(0);
  const lastStartedName = signal("");
  const localPairs = signal<Array<{ address: string; name: string; data: unknown }>>([]);
  let nextProbe: LocalNode | undefined;
  let ownExists = false;

  const network = managedNode(
    client,
    {
      exists: async () => ownExists,
      start: async (name: string) => {
        starts.set(starts() + 1);
        lastStartedName.set(name);
        return "invalid-synthetic-key";
      },
      stop: async () => {},
      status: async () => "running",
    },
    {
      pollMs: 60_000,
      probe: async () => nextProbe,
    },
  );

  const record = () => {
    void Storage.setItem(
      "onboarding-state",
      JSON.stringify({
        busy: network.busy(),
        starts: starts(),
        lastStartedName: lastStartedName(),
        localPairs: localPairs(),
        localNode: network.localNode()?.name ?? null,
        localPassword: network.localNode()?.password ?? null,
        exists: network.exists(),
        networkError: network.error(),
        pendingKeyLen: held ? held.device.sealed.publicKey.length : 0,
        pendingRecords: held ? held.records.length : -1,
      }),
    );
  };

  // Use the real localNodeTarget boundary so PasswordRequired and payload rules run verbatim.
  client.pairLocal = async (node: LocalNode, password?: string) => {
    const target = localNodeTarget(node, "macos", password);
    const data = JSON.parse(new TextDecoder().decode(target.data));
    localPairs.set([...localPairs(), { address: node.address, name: node.name, data }]);
    record();
  };

  effect(() => {
    network.busy();
    network.localNode();
    network.exists();
    network.error();
    starts();
    record();
  });

  cleanup(() => void client.close());

  return (
    <Window
      titleBar={{ style: "hidden" }}
      id="main"
      title="Vandra NSH"
      defaultSize={{ width: 1100, height: 760 }}
    >
      <View class="flex-1 bg-background text-foreground">
        <NativeApp client={client} network={network} />
        <View
          style={{
            position: "absolute",
            top: 56,
            right: 48,
            flexDirection: "row",
            gap: 2,
            opacity: 0,
          }}
        >
          <BaseButton
            testID="probe-enable-local"
            class="h-6 w-6"
            onPress={() => {
              nextProbe = SYNTHETIC_LOCAL;
            }}
          >
            enable
          </BaseButton>
          <BaseButton
            testID="probe-set-local"
            class="h-6 w-6"
            onPress={() => {
              nextProbe = SYNTHETIC_LOCAL;
              void network.refreshLocal();
            }}
          >
            set-local
          </BaseButton>
          <BaseButton
            testID="probe-set-local-password"
            class="h-6 w-6"
            onPress={() => {
              nextProbe = { ...SYNTHETIC_LOCAL, password: true };
              void network.refreshLocal();
            }}
          >
            set-pw
          </BaseButton>
          <BaseButton
            testID="probe-clear-local-timeout"
            class="h-6 w-6"
            onPress={() => {
              nextProbe = undefined;
              void network.refreshLocal();
            }}
          >
            timeout
          </BaseButton>
          <BaseButton
            testID="probe-seed-pending-identity"
            class="h-6 w-6"
            onPress={() => {
              void generateIdentity().then((sealed) => {
                held = {
                  device: {
                    sealed,
                    network: new Uint8Array(32).fill(0xab),
                    node: new Uint8Array(32).fill(0xcd),
                    url: "ws://127.0.0.1:7878/ws",
                  },
                  records: [],
                };
                record();
              });
            }}
          >
            seed-pending
          </BaseButton>
          <BaseButton
            testID="probe-fail-store-read"
            class="h-6 w-6"
            onPress={() => {
              failLoad = true;
              record();
            }}
          >
            fail-read
          </BaseButton>
          <BaseButton
            testID="probe-clear-store"
            class="h-6 w-6"
            onPress={() => {
              failLoad = false;
              held = undefined;
              record();
            }}
          >
            clear-store
          </BaseButton>
          <BaseButton
            testID="probe-set-exists"
            class="h-6 w-6"
            onPress={() => {
              ownExists = true;
              network.exists.set(true);
            }}
          >
            set-exists
          </BaseButton>
        </View>
      </View>
    </Window>
  );
});
