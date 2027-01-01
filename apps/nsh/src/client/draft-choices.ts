import type { Agent, Provider, Session } from "@vandra/app";
import type { DefaultPermissionPreference } from "../shared/defaultPermission.ts";
import { type DraftChoices, draftChoices } from "../shared/draftChoices.ts";

const order = (a: bigint, b: bigint) => (a < b ? -1 : a > b ? 1 : 0);
const sorted = new WeakMap<readonly Session[], Session[]>();
const latest = (rows: Session[]) => {
  const held = sorted.get(rows);
  if (held) return held;
  const next = rows
    .filter((session) => !session.parent)
    .sort((a, b) => order(b.createdMs, a.createdMs));
  sorted.set(rows, next);
  return next;
};

function isAntigravityAgent(agent: Pick<Agent, "id" | "name" | "agentAccounts">): boolean {
  return (
    agent.agentAccounts ||
    agent.id === "agy" ||
    agent.id.startsWith("agy-") ||
    agent.name.toLowerCase().includes("antigravity")
  );
}

/**
 * Rewrites a draft pick targeting a disabled or terminal agent (such as
 * Antigravity CLI) onto a usable equivalent on this machine, preferring
 * Antigravity over unrelated agents.
 */
export function resolveDraftPick(
  allAgents: readonly Agent[],
  selectable: readonly Agent[],
  picked: Partial<DraftChoices>,
): Partial<DraftChoices> {
  if (!picked.agent) return picked;
  if (selectable.some((a) => a.id === picked.agent)) return picked;
  const requested = allAgents.find((a) => a.id === picked.agent);
  if (!requested || (!requested.newWorkDisabled && !requested.terminal)) return picked;
  const preferred = isAntigravityAgent(requested)
    ? selectable.find((a) => a.id === "agy-acp" || isAntigravityAgent(a))
    : undefined;
  return {
    ...picked,
    agent: preferred?.id ?? "",
    provider: "",
    model: "",
    effort: "",
  };
}

/**
 * Explains when a draft's remembered/picked agent was disabled for new work
 * or terminal-only and fell back to an available agent on this machine.
 */
export function draftAgentFallback(
  allAgents: readonly Agent[],
  requestedAgentId: string | undefined,
  resolvedAgentId: string,
): { from: string; to: string } | undefined {
  if (!requestedAgentId || requestedAgentId === resolvedAgentId) return undefined;
  const requested = allAgents.find((a) => a.id === requestedAgentId);
  if (!requested || (!requested.newWorkDisabled && !requested.terminal)) return undefined;
  const resolved = allAgents.find((a) => a.id === resolvedAgentId);
  if (!resolved) return undefined;
  return {
    from: requested.name || requested.id,
    to: resolved.name || resolved.id,
  };
}

export function nativeDraftChoices(
  agents: Agent[],
  providers: Provider[],
  sessions: Session[],
  project: string | undefined,
  picked: Partial<DraftChoices>,
  allAgents: readonly Agent[] = agents,
  defaultPermissionPref?: DefaultPermissionPreference,
): DraftChoices {
  const enabled = agents.filter((agent) => !agent.newWorkDisabled);
  const mine = latest(sessions);
  const inProject = (session: Session) =>
    project !== undefined && (session.checkout || session.cwd) === project;
  const effectivePicked = resolveDraftPick(allAgents, enabled, picked);
  return draftChoices(
    enabled,
    providers,
    project === undefined
      ? mine
      : [...mine.filter(inProject), ...mine.filter((row) => !inProject(row))],
    effectivePicked,
    project === undefined,
    defaultPermissionPref,
  );
}
