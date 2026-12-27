import { create } from "@bufbuild/protobuf";
import {
  DeviceSchema,
  ProviderCatalogSchema,
  ProviderKind,
  ProviderModelListSchema,
  ProviderResolutionSchema,
  ProviderSchema,
} from "@vandra/app";
import { Button } from "agentui/native";
import { mount, Storage, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import type { DeviceCommand } from "./src/views/DeviceRows.tsx";
import { DevicesPage } from "./src/views/DevicesPage.tsx";
import { type ProviderCommand, ProviderEditor } from "./src/views/ProviderEditor.tsx";

mount(() => {
  const provider = signal(false);
  const deviceState = signal(new Map<string, DeviceCommand>());
  const providerState = signal(new Map<string, ProviderCommand>());
  let fail: (() => void) | undefined;
  const start = async (operation: "keep" | "save" | "delete") => {
    await new Promise<void>((_, reject) => {
      fail = () => {
        const error = "Unconfirmed request";
        if (operation === "keep")
          deviceState.set(new Map([["a", { operation, phase: "uncertain", error }]]));
        else providerState.set(new Map([["p", { operation, phase: "uncertain", error }]]));
        reject(new Error(error));
      };
      void Storage.setItem("started", operation);
    });
  };
  return (
    <Window id="action-locks" title="Action locks">
      <View class="flex-1">
        <Button testID="show-provider" onPress={() => provider.set(true)}>
          Provider
        </Button>
        <Button testID="lost-reply" onPress={() => fail?.()}>
          Lose reply
        </Button>
        <If
          when={provider()}
          else={
            <DevicesPage
              devices={[create(DeviceSchema, { key: "a", name: "Temporary", temporary: true })]}
              onKeep={() => start("keep")}
              onRevoke={async () => {}}
              onRename={async () => {}}
              commands={deviceState()}
              onCheckCommand={async () => {}}
              onDismissCommand={() =>
                deviceState.set(new Map([["a", { operation: "keep", phase: "uncertain" }]]))
              }
            />
          }
        >
          <ProviderEditor
            id="p"
            provider={create(ProviderSchema, {
              id: "p",
              name: "Provider",
              kind: ProviderKind.ACCOUNT,
            })}
            nodeName="Test"
            agents={[]}
            onCatalog={async () => create(ProviderCatalogSchema)}
            onResolve={async () => create(ProviderResolutionSchema)}
            onListModels={async () => create(ProviderModelListSchema)}
            onSave={() => start("save")}
            onDelete={() => start("delete")}
            commands={providerState()}
            onCheckCommand={async () => {}}
            onDismissCommand={() =>
              providerState.set(
                new Map([["p", { ...providerState().get("p")!, error: undefined }]]),
              )
            }
          />
        </If>
      </View>
    </Window>
  );
});
