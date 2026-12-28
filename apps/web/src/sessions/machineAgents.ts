import {
  type Agent,
  AgentAvailability,
  type AgentConfig,
  AgentFound,
  type AgentInstallation,
  type AgentInstallations,
  type AgentOperation,
  AgentPhase,
  type AgentRecipe,
  AgentState,
  type CustomAgent,
  InstallMethod,
  AgentAction as OperationAction,
} from "@vandra/app";
import type { StatusTone } from "@/components/status-mark";
import { type MessageKey, t } from "../shared/messages.ts";

// AgentAction is the one thing an agent's row offers first.
export type AgentAction =
  | { kind: "cancel"; operation: string }
  | { kind: "update"; installation: string }
  | { kind: "install"; method: InstallMethod; userPrefix: boolean }
  | { kind: "signIn" }
  | { kind: "choosePath" };

// AgentCapability is one capability reported by a Node for an agent.
export interface AgentCapability {
  id: string;
  label: string;
  supported: boolean;
}

// AgentLine is an agent added to a Node, as the Node reports it.
export interface AgentLine {
  id: string;
  name: string;
  recipe?: AgentRecipe;
  custom?: CustomAgent;
  revision: bigint;
  enabled: boolean;
  candidates: AgentInstallation[];
  // current is the program the agent runs, or the Node would run.
  current?: AgentInstallation;
  // chosen is the candidate the person chose, "" where the Node chooses.
  chosen: string;
  version: string;
  // latest is a newer release, where the Node says there is one.
  latest?: string;
  method: string;
  account: string;
  email: string;
  // operation is an install or update not ended.
  operation?: AgentOperation;
  status: { tone: StatusTone; label: string; busy: boolean };
  // note says, as the Node says it, why something is not as it would
  // be: why it cannot be updated from here, why the newest release
  // could not be learned, or why the last install or update failed.
  note: string;
  action?: AgentAction;
  // signIn says the agent may be signed in from here, whatever action
  // comes first.
  signIn: boolean;
  // capabilities are what this Node's version of the agent supports.
  capabilities: AgentCapability[];
}

export interface MachineAgentsInput {
  catalog: AgentRecipe[];
  configs: AgentConfig[];
  installations: Map<string, AgentInstallations>;
  operations: AgentOperation[];
  agents: Agent[];
}

const methodNames: Record<InstallMethod, string> = {
  [InstallMethod.UNSPECIFIED]: "",
  [InstallMethod.NATIVE]: "native",
  [InstallMethod.NPM]: "npm",
  [InstallMethod.HOMEBREW]: "Homebrew",
  [InstallMethod.BUN]: "Bun",
  [InstallMethod.VOLTA]: "Volta",
};
const methodName = (m: InstallMethod) => methodNames[m];

// A newer Node can report values this page does not know.
const foundKeys: Partial<Record<AgentFound, MessageKey>> = {
  [AgentFound.CHOSEN]: "agents.found.CHOSEN",
  [AgentFound.PREVIOUS]: "agents.found.PREVIOUS",
  [AgentFound.SERVICE_PATH]: "agents.found.SERVICE_PATH",
  [AgentFound.LOGIN_PATH]: "agents.found.LOGIN_PATH",
  [AgentFound.KNOWN_DIRECTORY]: "agents.found.KNOWN_DIRECTORY",
};
export const foundName = (f: AgentFound): string => {
  const key = foundKeys[f];
  return key ? t(key) : "";
};

const phaseKeys: Partial<Record<AgentPhase, MessageKey>> = {
  [AgentPhase.RUNNING]: "agents.phase.RUNNING",
  [AgentPhase.VERIFYING]: "agents.phase.VERIFYING",
};
const phaseName = (p: AgentPhase) => t(phaseKeys[p] ?? "agents.phase.WAITING");

const ended = (p: AgentPhase) =>
  p === AgentPhase.SUCCEEDED ||
  p === AgentPhase.FAILED ||
  p === AgentPhase.CANCELED ||
  p === AgentPhase.INTERRUPTED;

// phaseProgress is how far along its phases an operation is, for its bar.
export function phaseProgress(p: AgentPhase): number {
  switch (p) {
    case AgentPhase.WAITING:
      return 10;
    case AgentPhase.RUNNING:
      return 50;
    case AgentPhase.VERIFYING:
      return 90;
    default:
      return 100;
  }
}

// machineAgents are the rows of a Node's agents: those added and not
// removed, in the order they were added.
export function machineAgents(input: MachineAgentsInput): AgentLine[] {
  return input.configs
    .filter((c) => !c.removed)
    .sort((a, b) => Number(a.addedMs - b.addedMs) || a.id.localeCompare(b.id))
    .map((config) => agentLine(config, input));
}

function agentLine(config: AgentConfig, input: MachineAgentsInput): AgentLine {
  const recipe =
    config.source.case === "recipe"
      ? input.catalog.find((r) => r.id === config.source.value)
      : undefined;
  const custom = config.source.case === "custom" ? config.source.value : undefined;
  const found = input.installations.get(config.id);
  const candidates = found?.candidates ?? [];
  const agent = input.agents.find((a) => a.id === config.id);
  // What runs, else what the person chose, else the Node's first choice.
  const current =
    candidates.find((c) => agent?.installation && c.id === agent.installation) ??
    (config.installation ? candidates.find((c) => c.id === config.installation) : candidates[0]);
  const ops = input.operations
    .filter((o) => o.agent === config.id)
    .sort((a, b) => Number(b.createdMs - a.createdMs));
  const operation = ops.find((o) => !ended(o.phase));
  const last = ops[0];
  // What runs, else what an operation under way puts in its place.
  const latest =
    current?.latest?.newer === true
      ? current.latest.version
      : operation?.version && operation.version !== current?.version
        ? operation.version
        : undefined;
  const signedOut = agent?.state === AgentState.SIGNED_OUT;
  const method = custom
    ? custom.acp
      ? "ACP"
      : t("agents.custom")
    : current
      ? methodName(current.method)
      : operation
        ? methodName(operation.method)
        : "";
  const line: AgentLine = {
    id: config.id,
    name: config.name || recipe?.name || config.id,
    ...(recipe ? { recipe } : {}),
    ...(custom ? { custom } : {}),
    revision: config.revision,
    enabled: config.enabled,
    candidates,
    ...(current ? { current } : {}),
    chosen: config.installation,
    version: current?.version || agent?.version || "",
    ...(latest ? { latest } : {}),
    method,
    account: signedOut ? t("agents.signedOut") : (agent?.account?.label ?? ""),
    email: agent?.account?.email ?? "",
    ...(operation ? { operation } : {}),
    status: { tone: "success", label: t("agents.ready"), busy: false },
    note: "",
    signIn: signedOut && config.enabled && !!agent?.signIn,
    capabilities: agentCapabilities(agent),
  };
  const installable = recipe?.methods[0];
  // A failure is said while what it tried is still to do.
  const failure = last?.phase === AgentPhase.FAILED || last?.phase === AgentPhase.INTERRUPTED;
  const fail = (label: string) => ({ tone: "destructive" as const, label, busy: false });
  if (operation) {
    line.status = {
      tone: "info",
      label: operationLabel(operation),
      busy: true,
    };
    // The Node cancels an operation only before it verifies.
    if (operation.phase === AgentPhase.WAITING || operation.phase === AgentPhase.RUNNING)
      line.action = { kind: "cancel", operation: operation.id };
  } else if (!current) {
    if (installable) {
      line.status = failure
        ? fail(last.error?.message || last.error?.code || "")
        : { tone: "neutral", label: t("agents.notInstalled"), busy: false };
      const userPrefix =
        failure && last.error?.code === "prefix_not_writable" && installable.userPrefix;
      line.action = { kind: "install", method: installable.method, userPrefix };
    } else {
      line.status = fail(found?.problem || t("agents.notFound"));
      if (!custom) line.action = { kind: "choosePath" };
    }
  } else if (found?.problem) {
    line.status = fail(found.problem);
  } else if (current.availability !== AgentAvailability.AVAILABLE) {
    line.status = fail(current.problem || t("agents.unavailable"));
    if (!custom) line.action = { kind: "choosePath" };
  } else {
    const updateFailed = failure && last.action === OperationAction.UPDATE;
    if (!config.enabled) {
      line.status = { tone: "neutral", label: t("agents.off"), busy: false };
    } else if (agent?.state === AgentState.FAILED) {
      line.status = fail(agent.problem || t("agents.failed"));
    } else if (signedOut) {
      line.status = { tone: "warning", label: t("agents.signedOut"), busy: false };
    } else if (latest) {
      line.status = updateFailed
        ? fail(last.error?.message || last.error?.code || "")
        : { tone: "info", label: t("agents.updateTo", { version: latest }), busy: false };
    } else if (!agent) {
      line.status = { tone: "warning", label: t("agents.starting"), busy: true };
    }
    // A newer release may be what mends it, so it comes before signing in.
    if (latest && current.updatable) line.action = { kind: "update", installation: current.id };
    else if (line.signIn) line.action = { kind: "signIn" };
    line.note = installationNote(current, latest, updateFailed && latest ? last : undefined);
  }
  // An install that failed, while there is still nothing to run.
  if (!current && failure && !operation) line.note = last.error?.message || "";
  return line;
}

// agentCapabilities lists the per-Node capabilities reported for agent.
export function agentCapabilities(agent: Agent | undefined): AgentCapability[] {
  if (!agent || agent.terminal) return [];
  return [
    { id: "steer", label: t("agents.cap.steer"), supported: agent.steer },
    { id: "fork", label: t("agents.cap.fork"), supported: agent.fork },
    { id: "compact", label: t("agents.cap.compact"), supported: agent.compact },
    {
      id: "compactInstructions",
      label: t("agents.cap.compactInstructions"),
      supported: agent.compactInstructions,
    },
    {
      id: "livePermission",
      label: t("agents.cap.livePermission"),
      supported: agent.livePermission,
    },
    { id: "stops", label: t("agents.cap.stops"), supported: agent.stops },
    { id: "reattach", label: t("agents.cap.reattach"), supported: agent.reattach },
    { id: "usage", label: t("agents.cap.usage"), supported: agent.usage },
    { id: "planLimits", label: t("agents.cap.planLimits"), supported: agent.planLimits },
  ];
}

// installationNote is why current, which runs, is not as it would be:
// the last update failed, a newer release cannot be had from here, or
// the newest release could not be learned.
function installationNote(
  current: AgentInstallation,
  latest: string | undefined,
  failed: AgentOperation | undefined,
): string {
  if (failed) return failed.error?.message || failed.error?.code || "";
  if (latest && !current.updatable && current.updateProblem)
    return t("agents.cannotUpdate", { why: current.updateProblem });
  const problem = current.latest?.problem;
  if (!problem) return "";
  return current.latest?.version ? problem : t("agents.checkFailed", { problem });
}

export type AddableRecipe = { id: string; name: string; agentId: string };

// A session keeps its agent id after removal. Only the same recipe can
// reclaim it, even if a custom agent once used the recipe's default id.
export function addable(catalog: AgentRecipe[], configs: AgentConfig[]): AddableRecipe[] {
  const taken = [...configs.map((c) => c.id), ...catalog.map((r) => r.id)];
  const options: AddableRecipe[] = [];
  for (const { id, name } of catalog) {
    const matches = configs.filter((c) => c.source.case === "recipe" && c.source.value === id);
    if (matches.some((c) => !c.removed)) continue;
    const previous = configs.find((c) => c.id === id);
    const agentId =
      previous && !matches.includes(previous) ? (matches[0]?.id ?? customAgentId(id, taken)) : id;
    options.push({ id, name, agentId });
  }
  return options;
}

// customAgentId is an id for an agent the person names, unlike any the
// Node has used or a catalog's agent would take.
export function customAgentId(name: string, taken: Iterable<string>): string {
  const used = new Set(taken);
  const base =
    name
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, "-")
      .replace(/^[^a-z]+/, "")
      .replace(/-+$/, "")
      .slice(0, 28)
      .replace(/-+$/, "") || "agent";
  if (!used.has(base)) return base;
  for (let n = 2; ; n++) {
    const id = `${base}-${n}`;
    if (!used.has(id)) return id;
  }
}

// argLines are the arguments a person typed one to a line, each as it
// is; an empty line is none.
export function argLines(text: string): string[] {
  return text.split(/\r?\n/).filter((line) => line !== "");
}

function operationLabel(operation: AgentOperation): string {
  const wait = operation.wait;
  if (operation.phase !== AgentPhase.WAITING || !wait) return phaseName(operation.phase);
  const reason = wait.refreshing
    ? t("agents.checkingWork")
    : wait.phase === AgentPhase.WAITING
      ? t("agents.waitingForWork", { sessions: wait.backgroundSessions, leases: wait.activeLeases })
      : phaseName(wait.phase);
  return wait.operation === operation.id
    ? reason
    : t("agents.queuedBehind", { agent: wait.agent, operation: wait.operation, reason });
}
