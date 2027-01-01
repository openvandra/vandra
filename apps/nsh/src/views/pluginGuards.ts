import type {
  AdmissionSettings,
  Agent,
  Password,
  PluginGrant,
  PluginInstance,
  RouterSettings,
  Session,
} from "@vandra/app";
import { agentDisplayName } from "../shared/vendor.ts";
import { sanitizePluginText } from "./pluginText.ts";

export type DisableGuard = {
  readonly requiredPhrase: "" | "stops agent" | "stops admission";
  readonly activeSessionCount?: number;
  readonly activeSessionTitles: readonly string[];
  readonly lockoutRisk: "none" | "sole-method" | "unverified";
  readonly alternativeMethods: readonly string[];
};

export type CustomAgentRow = {
  readonly id: string;
  readonly name: string;
  readonly version: string;
  readonly problem: string;
  readonly ready: boolean;
  readonly signedOut: boolean;
  readonly failed: boolean;
};

export function routerSelected(id: string, settings: RouterSettings, node?: string) {
  if (Object.keys(settings.nodes).length) return !!node && settings.nodes[node] === id;
  return settings.router === id;
}

export function isDangerousPlugin(instance: Pick<PluginInstance, "id" | "kind">): boolean {
  return instance.id === "dangerous" || instance.kind === "approvals";
}

export function isAgentInstance(instance: Pick<PluginInstance, "id" | "kind">): boolean {
  return instance.kind === "agent";
}

export function isAdmissionInstance(instance: Pick<PluginInstance, "id" | "kind">): boolean {
  return instance.kind === "admission" || instance.id === "password" || instance.id === "oidc";
}

export function pluginDisableGuard(
  instance: Pick<PluginInstance, "id" | "kind">,
  context: {
    readonly sessions?: readonly Session[];
    readonly password?: Password;
    readonly admissionMethods?: readonly AdmissionSettings[];
    readonly admissionVerified?: boolean;
  },
): DisableGuard {
  if (isAgentInstance(instance)) {
    const matching = (context.sessions ?? []).filter((s) => s.agent === instance.id && !s.unlisted);
    return {
      requiredPhrase: "stops agent",
      activeSessionCount: context.sessions ? matching.length : undefined,
      activeSessionTitles: matching.slice(0, 5).map((s) => sanitizePluginText(s.title, 80) || s.id),
      lockoutRisk: "none",
      alternativeMethods: [],
    };
  }
  if (isAdmissionInstance(instance)) {
    if (context.admissionVerified === false) {
      return {
        requiredPhrase: "stops admission",
        activeSessionCount: 0,
        activeSessionTitles: [],
        lockoutRisk: "unverified",
        alternativeMethods: [],
      };
    }
    const alternatives: string[] = [];
    if (instance.id !== "password" && context.password?.enabled) {
      alternatives.push("Password");
    }
    for (const method of context.admissionMethods ?? []) {
      if (method.id !== instance.id && method.enabled && method.active) {
        alternatives.push(sanitizePluginText(method.name || method.id, 64));
      }
    }
    const verified = context.password !== undefined || context.admissionMethods !== undefined;
    return {
      requiredPhrase: "stops admission",
      activeSessionCount: 0,
      activeSessionTitles: [],
      lockoutRisk: !verified ? "unverified" : alternatives.length === 0 ? "sole-method" : "none",
      alternativeMethods: alternatives,
    };
  }
  return {
    requiredPhrase: "",
    activeSessionCount: 0,
    activeSessionTitles: [],
    lockoutRisk: "none",
    alternativeMethods: [],
  };
}

export function matchesConfirmationPhrase(expected: string, typed: string): boolean {
  if (!expected) return true;
  return typed.trim() === expected;
}

export function permissionState(
  grants: readonly PluginGrant[],
  permission: string,
  now = Date.now(),
): "requested" | "granted" | "revoked" | "expired" {
  const matching = grants.filter((grant) => grant.permission === permission);
  if (!matching.length) return "requested";
  const live = matching.filter((grant) => !grant.revoked);
  if (!live.length) return "revoked";
  return live.some((grant) => grant.expiresMs === 0n || grant.expiresMs > BigInt(now))
    ? "granted"
    : "expired";
}

export type PluginConfirmation = {
  target: string;
  generation: string;
  permission?: string;
};

export function confirmationMatches(dialog: PluginConfirmation, key: string, generation: string) {
  return dialog.target === key && dialog.generation === generation;
}

export function canStop(guard: DisableGuard, typed: string) {
  return guard.lockoutRisk === "none" && matchesConfirmationPhrase(guard.requiredPhrase, typed);
}

export function runtimeAllowed(
  action: "enable" | "disable" | "restart" | "retry" | "revoke",
  hosted: boolean | undefined,
  fresh: boolean | undefined,
  allowed: boolean | undefined,
  guard: DisableGuard,
) {
  if (allowed === false || hosted === false) return false;
  if (action === "enable") return fresh !== false;
  if (action === "disable" || action === "revoke") return guard.lockoutRisk === "none";
  return true;
}

export function buildCustomAgentRows(
  plugins: readonly PluginInstance[],
  agents: readonly Agent[],
): readonly CustomAgentRow[] {
  const shipped = new Set(plugins.map((p) => p.id));
  const out: CustomAgentRow[] = [];
  for (const agent of agents) {
    if (shipped.has(agent.id)) continue;
    out.push({
      id: agent.id,
      name: sanitizePluginText(agentDisplayName(agent), 128),
      version: sanitizePluginText(agent.version, 64),
      problem: sanitizePluginText(agent.problem, 200),
      ready: agent.state === 1,
      signedOut: agent.state === 2,
      failed: agent.state === 3,
    });
  }
  return out;
}
