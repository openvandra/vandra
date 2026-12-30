import "./src/runtime/message-channel.ts";
import { create, toBinary } from "@bufbuild/protobuf";
import { Uncertain } from "@openvandra/keywire/state";
import { PluginDetailSchema, PluginInstanceSchema } from "@vandra/app";
import { Button } from "agentui/native";
import { cleanup, mount, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { NativeClient } from "./src/client/client.ts";
import type { PluginRemote } from "./src/client/plugins.ts";
import { languagePreference } from "./src/language.ts";
import { Plugins } from "./src/Plugins.tsx";

mount(() => {
  languagePreference.set("en");
  const client = new NativeClient();
  cleanup(() => void client.close());
  const selected = signal<string | undefined>(undefined);
  const state = {
    ...client.snapshot,
    networkId: "net",
    nodeId: "a",
    nodeResourceId: "first",
    machines: [
      { node: "first", name: "First" },
      { node: "second", name: "Second", offline: true },
    ],
    sidebarNodes: [
      { key: "b", resource: "second", name: "Second", sessions: [], projects: [], requests: [] },
    ],
  };
  const plugins = [
    create(PluginInstanceSchema, { id: "claude", kind: "agent", enabled: true }),
    create(PluginInstanceSchema, { id: "password", kind: "admission", enabled: true }),
    create(PluginInstanceSchema, { id: "oidc", kind: "admission", enabled: true }),
    create(PluginInstanceSchema, { id: "sticky", kind: "router", enabled: true }),
  ];
  client.plugins.seedList("net", "b", plugins);
  const detail = create(PluginDetailSchema, { plugin: plugins[3] });
  const remote: PluginRemote = {
    pendingCommands: () => [],
    command: async () => {
      throw new Uncertain(new Uint8Array(16), "lost");
    },
    outcome: async () => ({ state: "unknown", epoch: Uint8Array.of(1) }),
    query: async () => toBinary(PluginDetailSchema, detail),
  };
  void client.plugins.restart("net", "b", remote, "sticky").catch(() => {});
  client.remoteForNode = () => {
    throw new Error("An offline machine must be excluded before looking up its connection.");
  };
  const wrongTarget = () => {
    throw new Error("Opened active machine settings for another machine.");
  };
  return (
    <Window id="plugin-targets" title="Plugin targets">
      <View class="flex-1 min-h-0 bg-background text-foreground">
        <Button testID="probe-list" onPress={() => selected.set(undefined)}>
          Show list
        </Button>
        <Plugins
          client={client}
          state={state}
          selectedMachine="b"
          selectedPlugin={selected()}
          onSelect={(_, instance) => selected.set(instance)}
          onOpenUpdates={wrongTarget}
          onOpenProviders={wrongTarget}
          onOpenOwnConfig={wrongTarget}
          onOpenChildDefaults={wrongTarget}
          onOpenJoining={wrongTarget}
          onOpenMachine={wrongTarget}
        />
      </View>
    </Window>
  );
});
