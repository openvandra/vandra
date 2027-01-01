import { cleanup, computed, effect, signal } from "nsh";
import { UpdateMachine, updateMachines } from "./client/bulk-updates.ts";
import type { NativeClient, Snapshot } from "./client/client.ts";
import { NetworkSettingsClient } from "./client/network-settings.ts";
import { pluginMachines } from "./client/plugin-target.ts";
import { sharedText } from "./shared/messages.ts";
import { UpdatesPage } from "./views/UpdatesPage.tsx";

export function MachineUpdates(props: {
  client: NativeClient;
  state: Snapshot;
  onOpenNotes: (url: string) => void;
}) {
  const machines = new Map<string, UpdateMachine>();
  const revision = signal(0);
  let version = 0;
  const changed = () => revision.set(++version);
  const busy = signal<"check" | "install" | undefined>(undefined);
  const roster = computed(() => pluginMachines(props.state));
  const clear = () => {
    for (const machine of machines.values()) machine.close();
    machines.clear();
  };
  cleanup(clear);
  let scope = "";
  effect(() => {
    const { networkId, nodeId, connected } = props.state;
    const next = `${networkId}:${nodeId}`;
    if (scope !== next) {
      clear();
      scope = next;
    }
    const present = new Set<string>();
    for (const { id, offline } of roster()) {
      if (!connected || offline) continue;
      const remote = props.client.remoteForNode(networkId, id);
      if (remote?.state !== "connected") continue;
      present.add(id);
      const previous = machines.get(id);
      if (previous?.remote === remote) continue;
      previous?.close();
      const active = id === nodeId;
      const manager = active ? props.client.networkSettings : new NetworkSettingsClient();
      machines.set(id, new UpdateMachine(remote, manager, id, active, changed));
    }
    for (const [id, machine] of machines) {
      if (present.has(id)) continue;
      machine.close();
      machines.delete(id);
    }
    changed();
  });
  const rows = computed(() => {
    revision();
    return roster().map(({ id, name }) => {
      const machine = machines.get(id);
      const state = machine?.manager.snapshot;
      const pending = (key: string) =>
        !!state?.pendingActions.has(key) || !!state?.recoveries?.some((r) => r.action === key);
      const agents = machine?.agents ?? [];
      return {
        key: id,
        name,
        update: state?.update,
        running: state?.running,
        peer: id === props.state.nodeId ? undefined : machine?.manager,
        recoveries: state?.recoveries,
        pendingActions: state?.pendingActions,
        checking: pending("update:check"),
        installing: pending("update:install"),
        togglingAuto: pending("update:auto"),
        disabled: !machine || state?.syncing || !!busy(),
        error: machine ? machine.problem : sharedText("devices.offline"),
        agents: agents.map((row) => `${row.name} ${row.version}`).join("\n"),
        agentCount: agents.length,
        release: machine?.release,
      };
    });
  });
  const agentCount = () => rows().reduce((total, row) => total + row.agentCount, 0);
  const batch = async (action: "check" | "install") => {
    if (busy()) return;
    busy.set(action);
    try {
      if (action === "check")
        await Promise.all([...machines.values()].map((machine) => machine.check()));
      else await updateMachines(machines, props.client.entryNodeKey);
    } finally {
      busy.set(undefined);
    }
  };
  return (
    <UpdatesPage
      nodes={rows()}
      onOpenNotes={props.onOpenNotes}
      onCheckAll={
        rows().some((row) => !row.disabled) || busy() ? () => void batch("check") : undefined
      }
      checkingAll={busy() === "check"}
      updateAllPending={busy() === "install"}
      agentCount={agentCount()}
      updateAllCount={agentCount() + rows().filter((row) => row.release).length}
      onUpdateAll={() => void batch("install")}
      onCheck={(key) =>
        void machines
          .get(key)
          ?.manager.checkUpdate()
          .catch(() => {})
      }
      onInstall={(key, force, confirm) => {
        const machine = machines.get(key);
        if (!machine) return;
        void machine.manager.installUpdate(force).catch(() => {
          if (machines.get(key) === machine && machine.manager.snapshot.running) confirm?.();
        });
      }}
      onDismissRunning={(key) => machines.get(key)?.manager.dismissRunning()}
      onAutoCheck={(key, enabled) =>
        void machines
          .get(key)
          ?.manager.autoUpdate(enabled)
          .catch(() => {})
      }
    />
  );
}
