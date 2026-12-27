import { create } from "@bufbuild/protobuf";
import { Uncertain } from "@openvandra/keywire/state";
import {
  DeviceSchema,
  ProviderCatalogSchema,
  ProviderKind,
  ProviderModelListSchema,
  ProviderResolutionSchema,
  ProviderSchema,
} from "@vandra/app";
import { cleanup, mount, Storage, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import type { NativeClient, Snapshot } from "./src/client/client.ts";
import { machine, paired } from "./src/client/resume-machines.ts";
import { DevicesPage } from "./src/views/DevicesPage.tsx";
import { ProviderEditor } from "./src/views/ProviderEditor.tsx";

mount(() => {
  const state = signal<Snapshot>();
  const provider = signal(false);
  let client: NativeClient;
  let stop: (() => void) | undefined;
  cleanup(() => stop?.());
  let writes = 0;
  void (async () => {
    provider.set((await Storage.getItem("scene")) === "provider");
    const fixture = await paired([machine(9, {})]);
    client = fixture.client;
    let first = "";
    const lost = new Uint8Array(16).fill(8);
    Object.assign(client.network!.activeNode()!.remote, {
      command: async (name: string) => {
        void Storage.setItem("writes", String(++writes));
        if (writes === 1) {
          first = name;
          throw new Uncertain(lost, "Lost reply");
        }
        if (writes === 2) void Storage.setItem("sameAction", String(name === first));
        return { accepted: true };
      },
      outcome: async (id: Uint8Array) => {
        void Storage.setItem("checked", String(String(id) === String(lost)));
        return { state: "unknown" };
      },
    });
    const unwatch = client.watch(state.set);
    stop = () => {
      unwatch();
      void client.close();
      fixture.cluster.restore();
    };
  })();
  const tablet = create(DeviceSchema, { key: "a", name: "Tablet", os: "ios", temporary: true });
  return (
    <Window id="device-recovery" title="Vandra">
      <View class="flex-1 bg-background p-4">
        <If when={state() && !provider()}>
          <DevicesPage
            devices={[tablet]}
            commands={state()!.deviceCommands}
            commandActions={state()!.deviceCommandActions}
            onRevoke={(key) => client.revokeDevice(key)}
            onStopRevoke={(key) => client.stopRevoke(key)}
            onRename={(key, name) => client.renameDevice(key, name)}
            onKeep={(key) => client.keepDevice(key)}
            onCheckCommand={(key, op) => client.checkDeviceCommand(key, op)}
            onDismissCommand={(key, op) => client.abandonDeviceCommand(key, op)}
          />
        </If>
        <If when={state() && provider()}>
          <ProviderEditor
            id="p"
            provider={create(ProviderSchema, {
              id: "p",
              name: "Sample account",
              kind: ProviderKind.ACCOUNT,
            })}
            nodeName="Test"
            agents={[]}
            commands={state()!.providerCommands}
            commandActions={state()!.providerCommandActions}
            onCatalog={async () => create(ProviderCatalogSchema)}
            onResolve={async () => create(ProviderResolutionSchema)}
            onListModels={async () => create(ProviderModelListSchema)}
            onSave={(input) => {
              if (writes > 0) void Storage.setItem("fresh", String(input.secret === "second"));
              return client.saveProvider(input);
            }}
            onDelete={(id, expected) => client.deleteProvider(id, expected)}
            onCheckCommand={(id, op) => client.checkProviderCommand(id, op)}
            onDismissCommand={(id, op) => client.abandonProviderCommand(id, op)}
          />
        </If>
      </View>
    </Window>
  );
});
