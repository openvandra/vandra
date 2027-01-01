import type { Remote } from "@openvandra/keywire/state";
import { AgentPhase, newOperationId, refreshAgents, type Update, UpdateState } from "@vandra/app";
import {
  type AssistantData,
  assistantRows,
  runAssistantAction,
  watchAssistants,
} from "./assistant-install.ts";
import type { NetworkSettingsClient } from "./network-settings.ts";
import { guardFor } from "./write-guard.ts";

export function updateOffered(update: Update | undefined): boolean {
  return (
    !!update?.available &&
    !update.unsupported &&
    update.state !== UpdateState.DOWNLOADING &&
    update.state !== UpdateState.READY &&
    update.state !== UpdateState.CHECKING
  );
}

// An accepted command may precede its operation row. Only the Node can finish it.
export function agentResult(data: AssistantData | undefined, ids: string[]) {
  const operations = ids.map((id) => data?.operations.find((op) => op.id === id));
  if (
    operations.some(
      (op) =>
        !op ||
        ![
          AgentPhase.SUCCEEDED,
          AgentPhase.FAILED,
          AgentPhase.CANCELED,
          AgentPhase.INTERRUPTED,
        ].includes(op.phase),
    )
  )
    return;
  const failed = operations.find((op) => op?.phase !== AgentPhase.SUCCEEDED);
  return failed ? { error: failed.error?.message || failed.agent || failed.id } : { error: "" };
}

export class UpdateMachine {
  private data?: AssistantData;
  error = "";
  private closed = false;
  private readonly stop: () => void;
  private settle?: () => void;
  private mirrorError = "";
  constructor(
    readonly remote: Remote,
    readonly manager: NetworkSettingsClient,
    key: string,
    active: boolean,
    private changed: () => void,
  ) {
    const guard = guardFor(remote);
    guard?.want("bulk-updates", true);
    const unguard = guard?.watch(changed);
    if (!active) {
      manager.attach(remote, key);
      manager.select("updates");
    }
    const unwatch = manager.watch(changed);
    const close = watchAssistants(
      remote,
      (data) => {
        this.data = data;
        this.settle?.();
        changed();
      },
      (cause) => {
        this.mirrorError = cause.message;
        this.settle?.();
        changed();
      },
    );
    this.stop = () => {
      close();
      unwatch();
      unguard?.();
      guard?.want("bulk-updates", false);
      if (!active) manager.attach(undefined);
    };
  }
  close() {
    this.closed = true;
    this.settle?.();
    this.stop();
  }
  get problem() {
    return this.error || this.mirrorError || this.manager.snapshot.error;
  }
  get ready() {
    const state = this.manager.snapshot;
    return (
      !this.closed &&
      this.remote.state === "connected" &&
      !state.syncing &&
      !state.pending &&
      !state.recoveries?.some((r) => r.action.startsWith("update:"))
    );
  }
  get agents() {
    if (!this.ready || !this.data || guardFor(this.remote)?.status(["agent.update"]) === "refused")
      return [];
    return assistantRows(this.data).filter((row) => row.action === "update");
  }
  get release() {
    const { update, running } = this.manager.snapshot;
    if (this.ready && !running && updateOffered(update) && !update?.availableRefused)
      return update?.available;
    return undefined;
  }
  async check() {
    if (!this.ready) return;
    this.error = "";
    await Promise.all([
      this.manager.checkUpdate().catch(() => {}),
      refreshAgents(this.remote)
        .then((result) => {
          if (!result.accepted) this.error = result.message || result.code;
        })
        .catch((cause) => {
          this.error = String(cause);
        }),
    ]);
    if (!this.closed) this.changed();
  }
  async updateAgents(rows: ReturnType<typeof assistantRows>) {
    this.error = "";
    const ids: string[] = [];
    await Promise.all(
      rows.map(async (row) => {
        try {
          const id = newOperationId();
          const reply = await runAssistantAction(this.remote, row, id);
          if (reply?.accepted) ids.push(id);
          else this.error = reply?.message || reply?.code || row.name;
        } catch (cause) {
          this.error = String(cause);
        }
      }),
    );
    if (ids.length)
      await new Promise<void>((resolve) => {
        this.settle = () => {
          const result = agentResult(this.data, ids);
          if (!result && !this.closed && !this.mirrorError) return;
          this.error ||= result?.error || this.mirrorError;
          this.settle = undefined;
          resolve();
        };
        this.settle();
      });
    if (!this.closed) this.changed();
  }
}

export async function updateMachines(machines: Map<string, UpdateMachine>, entry: string) {
  const plan = Array.from(machines, ([key, machine]) => ({
    key,
    machine,
    agents: machine.agents,
    release: machine.release,
  }));
  // Each peer can finish independently. Keep the connection's entry Node up
  // until all other installation requests have settled.
  const tasks = plan.map(async (item) => {
    await item.machine.updateAgents(item.agents);
    if (item.key !== entry) await install(item);
  });
  async function install({ machine, release }: (typeof plan)[number]) {
    if (release && machine.release === release && !machine.error)
      await machine.manager.installUpdate(false).catch(() => {});
  }
  await Promise.all(tasks);
  const last = plan.find((item) => item.key === entry);
  if (last) await install(last);
}
