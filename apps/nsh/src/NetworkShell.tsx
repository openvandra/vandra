import { Button, MessageError, Text } from "agentui/native";
import { cleanup, Storage, signal, View } from "nsh";
import { AnonymousWorkspace } from "./AnonymousWorkspace.tsx";
import { NativeClient } from "./client/client.ts";
import { resumeOnForeground, storeOnLeave } from "./client/lifecycle.ts";
import { pendingInvite } from "./client/native-links.ts";
import { SavedNetworks } from "./client/networks.ts";
import { PluginMemory } from "./client/plugins.ts";
import { storedSidebarSeen } from "./client/sidebar-seen.ts";
import { storedDrafts } from "./draft-box.ts";
import { ForgetPairing } from "./ForgetPairing.tsx";
import { shellIdentityStore } from "./identity.ts";
import type { ManagedNetwork } from "./managed-node.ts";
import { NativeApp } from "./NativeApp.tsx";
import { clearNotices } from "./notifications.ts";
import { WorkspaceChoice } from "./views/WorkspaceChoice.tsx";

export function NetworkShell(
  props: {
    createClient?: (account: string, plugins: PluginMemory) => NativeClient;
    network?: ManagedNetwork;
  } = {},
) {
  const catalog = new SavedNetworks({
    read: () => Storage.getItem("native-networks"),
    write: (value) => Storage.setItem("native-networks", value),
  });
  const plugins = new Map<string, PluginMemory>();
  const pluginMemory = (account: string) => {
    let memory = plugins.get(account);
    if (!memory) {
      memory = new PluginMemory();
      plugins.set(account, memory);
    }
    return memory;
  };
  const invitation = pendingInvite();
  const entries = signal(catalog.value.networks);
  const selected = signal<string | undefined>(undefined);
  const busy = signal(false);
  const anonymous = signal(false);
  const error = signal("");
  let client: NativeClient | undefined;
  let closed = false;
  cleanup(() => {
    closed = true;
    void client?.close();
  });
  void catalog
    .load()
    .then(() => {
      if (closed) return;
      entries.set(catalog.value.networks);
      selected.set(catalog.value.selected);
    })
    .catch((cause) => error.set(String(cause)));
  const choose = async (account?: string) => {
    if (busy() || account === selected()) return;
    busy.set(true);
    error.set("");
    try {
      if (account) await catalog.select(account);
      else await catalog.add();
      await client?.close();
      clearNotices();
      if (closed) return;
      entries.set(catalog.value.networks);
      selected.set(catalog.value.selected);
    } catch (cause) {
      if (!closed) error.set(String(cause));
    } finally {
      if (!closed) busy.set(false);
    }
  };
  const picker = (
    active: NativeClient,
    version: () => number | undefined,
    paired: boolean,
    owned = false,
  ) => (
    <If when={paired || entries().length > 1}>
      <View class="gap-2">
        <Button variant="ghost" onPress={() => anonymous.set(true)}>
          Anonymous shares
        </Button>
        <WorkspaceChoice
          testID="saved-networks"
          title="Networks"
          items={entries().map((n, index) => ({
            value: n.account,
            label:
              entries().filter((other) => other.name === n.name).length > 1
                ? `${n.name} · ${index + 1}`
                : n.name,
          }))}
          value={selected() ?? null}
          disabled={busy()}
          onValueChange={(account) => void choose(account)}
        />
        <Button
          variant="ghost"
          disabled={busy() || entries().length >= 8}
          onPress={() => void choose()}
        >
          Add Network
        </Button>
        <If when={paired && !owned}>
          <ForgetPairing
            testID="forget-network"
            disabled={busy()}
            version={version()}
            onForget={(asked) => {
              if (busy() || client !== active) return;
              busy.set(true);
              void active
                .forget(asked)
                .catch((cause) => error.set(String(cause)))
                .finally(() => {
                  if (!closed) busy.set(false);
                });
            }}
          />
        </If>
        <If when={error()}>
          <MessageError title={error()} />
        </If>
      </View>
    </If>
  );
  return (
    <View class="flex-1 min-h-0 bg-background text-foreground">
      <If
        when={anonymous()}
        else={
          <If
            when={selected()}
            else={
              <View class="p-4">
                <Text>{error() || "Loading saved Networks…"}</Text>
              </View>
            }
          >
            <Each of={selected() ? [selected()!] : []} key={(account) => account}>
              {(account) => (
                <NetworkSlot
                  invitation={invitation}
                  onAnonymous={() => anonymous.set(true)}
                  createClient={props.createClient}
                  account={account()}
                  plugins={pluginMemory(account())}
                  network={account() === "primary" ? props.network : undefined}
                  picker={picker}
                  onClient={(next) => {
                    client = next;
                    if (account() !== "primary") void props.network?.attach(undefined);
                  }}
                  onName={async (name) => {
                    if (busy()) return;
                    try {
                      await catalog.rename(account(), name);
                      if (!closed) entries.set(catalog.value.networks);
                    } catch (cause) {
                      if (!closed) error.set(String(cause));
                    }
                  }}
                />
              )}
            </Each>
          </If>
        }
      >
        <AnonymousWorkspace onBack={() => anonymous.set(false)} />
      </If>
    </View>
  );
}
function NetworkSlot(props: {
  invitation: ReturnType<typeof pendingInvite>;
  onAnonymous: () => void;
  account: string;
  plugins: PluginMemory;
  network?: ManagedNetwork;
  createClient?: (account: string, plugins: PluginMemory) => NativeClient;
  picker: (
    client: NativeClient,
    version: () => number | undefined,
    paired: boolean,
    owned?: boolean,
  ) => import("nsh").JSX.Element;
  onClient: (client: NativeClient) => void;
  onName: (name: string) => Promise<void>;
}) {
  const client =
    props.createClient?.(props.account, props.plugins) ??
    new NativeClient(shellIdentityStore(props.account), storedDrafts(props.account), {
      pluginMemory: props.plugins,
      sidebarSeen: storedSidebarSeen(props.account),
    });
  props.onClient(client);
  resumeOnForeground(client);
  storeOnLeave(client);
  let lastName = "";
  const version = signal(client.snapshot.pairingVersion);
  cleanup(
    client.watch((state) => {
      version.set(state.pairingVersion);
      if (state.phase === "paired" && state.networkName && state.networkName !== lastName) {
        lastName = state.networkName;
        void props.onName(lastName);
      }
    }),
  );
  cleanup(() => void client.close());
  if (props.network) void props.network.attach(client);
  else void client.restore();
  return (
    <NativeApp
      invitation={props.invitation}
      client={client}
      onAnonymous={props.onAnonymous}
      persistent
      network={props.network}
      networkPicker={(paired) => props.picker(client, version, paired, props.network?.owned())}
    />
  );
}
