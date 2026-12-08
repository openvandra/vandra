import {
  type Agent,
  AgentUse,
  type Engine,
  limitsId,
  type Provider,
  ProviderKind,
  type ProviderLimits,
  type Session,
  SessionState,
} from "@vandra/app";
import type { PlanLimits } from "./planLimits.ts";
import { usersOf } from "./providers.ts";

// QuotaNode is one of the Network's machines, as its Node mirrors it.
export interface QuotaNode {
  // key is its entry's key; node, its id as bridges name it.
  key: string;
  node: string;
  name: string;
  agents: Agent[];
  providers: Provider[];
  // limits are its plan observations with the Network's others'.
  limits: PlanLimits;
  sessions: Session[];
}

// QuotaExit is an Exit: what it lends and the limits of each.
export interface QuotaExit {
  id: string;
  name: string;
  engines: Engine[];
  limits: PlanLimits;
}

// A source is what a turn's tokens count against: an agent's own sign-in
// on a machine, a provider, or what an Exit lends.
export type SourceRef =
  | { kind: "own"; node: string; agent: string }
  | { kind: "provider"; agent: string; provider: string }
  | { kind: "exit"; exit: string; engine: string; engineProvider: string };

export interface QuotaSession {
  // key is unique on the Network: its Node's key and its id.
  key: string;
  nodeKey: string;
  node: string;
  id: string;
  title: string;
  // agent is the agent running it; source, the one its turns count against.
  agent: string;
  provider: string;
  model: string;
  effort: string;
  running: boolean;
  source: string;
}

export interface QuotaSource {
  id: string;
  ref: SourceRef;
  // agent is whose models answer: the tab it is under.
  agent: string;
  name: string;
  exit: boolean;
  // limits are its plan's, if it has one; an endpoint has none.
  limits?: ProviderLimits | undefined;
  sessions: QuotaSession[];
}

export interface QuotaTab {
  agent: string;
  name: string;
  sources: QuotaSource[];
}

export const sourceId = (ref: SourceRef): string =>
  ref.kind === "own"
    ? `own:${ref.node}:${ref.agent}`
    : ref.kind === "provider"
      ? `provider:${ref.agent}:${ref.provider}`
      : `exit:${ref.exit}:${ref.engine}:${ref.engineProvider}`;

const sourceAgent = (ref: SourceRef) => (ref.kind === "exit" ? ref.engine : ref.agent);

// sessionSource is what session's turns count against, from its Node's
// providers; undefined for a provider no longer there.
export function sessionSource(node: QuotaNode, session: Session): SourceRef | undefined {
  if (session.provider === "") return { kind: "own", node: node.node, agent: session.agent };
  const p = node.providers.find((p) => p.id === session.provider);
  if (!p) return undefined;
  if (p.kind !== ProviderKind.BRIDGE)
    return { kind: "provider", agent: session.agent, provider: p.id };
  if (p.exitId)
    return { kind: "exit", exit: p.exitId, engine: p.engine, engineProvider: p.engineProvider };
  return p.engineProvider
    ? { kind: "provider", agent: p.engine, provider: p.engineProvider }
    : { kind: "own", node: p.node, agent: p.engine };
}

// Sessions shown are those the user keeps in their lists, not ones
// another session started nor ones archived, that ran within the last
// week or run now.
const recentMs = 7 * 24 * 3_600_000;

// quotaTabs lists, by agent, every source the Network's machines can use:
// each machine's sign-in, the providers, and what each Exit lends; under
// each, the sessions using it.
export function quotaTabs(nodes: QuotaNode[], exits: QuotaExit[], now: number): QuotaTab[] {
  const tabs = new Map<string, QuotaTab>();
  const sources = new Map<string, QuotaSource>();
  const tab = (agent: string, name: string) => {
    const had = tabs.get(agent);
    if (had) return had;
    const t: QuotaTab = { agent, name: name || agent, sources: [] };
    tabs.set(agent, t);
    return t;
  };
  const add = (ref: SourceRef, name: string, limits?: ProviderLimits) => {
    const id = sourceId(ref);
    if (sources.has(id)) return;
    const agent = sourceAgent(ref);
    const source: QuotaSource = {
      id,
      ref,
      agent,
      name,
      exit: ref.kind === "exit",
      limits,
      sessions: [],
    };
    sources.set(id, source);
    tab(agent, "").sources.push(source);
  };
  for (const node of nodes) {
    for (const a of node.agents) tab(a.id, a.name);
  }
  for (const node of nodes) {
    for (const a of node.agents) {
      if (a.ownOff) continue;
      add(
        { kind: "own", node: node.node, agent: a.id },
        node.name,
        node.limits.get(limitsId("", a.id)),
      );
    }
  }
  for (const node of nodes) {
    for (const p of node.providers) {
      if (p.kind === ProviderKind.BRIDGE) continue;
      const limits =
        p.kind === ProviderKind.ACCOUNT ? node.limits.get(limitsId(p.id, "")) : undefined;
      for (const a of usersOf(p, node.agents))
        add({ kind: "provider", agent: a.id, provider: p.id }, p.name, limits);
    }
  }
  for (const exit of exits) {
    for (const e of exit.engines) {
      tab(e.agent, e.name);
      if (e.own)
        add(
          { kind: "exit", exit: exit.id, engine: e.agent, engineProvider: "" },
          exit.name,
          exit.limits.get(limitsId("", e.agent)),
        );
      for (const p of e.providers)
        add(
          { kind: "exit", exit: exit.id, engine: e.agent, engineProvider: p.id },
          `${exit.name} · ${p.name}`,
          exit.limits.get(limitsId(p.id, e.agent)),
        );
    }
  }
  for (const node of nodes) {
    for (const s of node.sessions) {
      const running = s.state !== SessionState.IDLE && s.state !== SessionState.UNSPECIFIED;
      if (s.parent || s.unlisted) continue;
      if (!running && Number(s.activeMs) < now - recentMs) continue;
      const ref = sessionSource(node, s);
      if (!ref) continue;
      const id = sourceId(ref);
      // A source no longer offered still shows who uses it.
      if (!sources.has(id)) add(ref, ref.kind === "exit" ? ref.exit : id);
      sources.get(id)!.sessions.push({
        key: `${node.key}:${s.id}`,
        nodeKey: node.key,
        node: node.node,
        id: s.id,
        title: s.title,
        agent: s.agent,
        provider: s.provider,
        model: s.model,
        effort: s.effort,
        running,
        source: id,
      });
    }
  }
  return [...tabs.values()].filter((t) => t.sources.length > 0);
}

// A move is how a session comes to use a source: a provider of its own
// Node, or a bridge it is to open; with the model and effort to keep.
export type Move =
  | { ok: true; provider: string; model: string; effort: string }
  | {
      ok: true;
      bridge: { node: string; engine: string; engineProvider: string };
      model: string;
      effort: string;
    }
  | { ok: false; reason: Refusal };

// Refusal says why a session cannot use a source.
export type Refusal =
  // It already does.
  | "same"
  // Its agent's sign-in is the only one its account permits it.
  | "fixed"
  // The source's sign-in may not answer for others.
  | "notLent"
  // It is another agent's: only by asking, with confirm.
  | "otherAgent"
  // Its agent cannot use it.
  | "unusable";

// mayBridge says whether agent's account lets it answer bridges.
const mayBridge = (agent: Agent | undefined) =>
  !agent?.restrictions?.restricted || agent.restrictions.allowed.includes(AgentUse.BRIDGE);

// Plans count alike only between a sign-in, an account and what an Exit
// lends of the same agent: there the model chosen means the same.
const plan = (source: QuotaSource, nodes: QuotaNode[]) => {
  const ref = source.ref;
  return (
    ref.kind !== "provider" ||
    nodes.some((n) =>
      n.providers.some((p) => p.id === ref.provider && p.kind === ProviderKind.ACCOUNT),
    )
  );
};

// move is how session comes to use source, or why it cannot. Another
// agent's source needs confirmed, as asked for on purpose.
export function move(
  session: QuotaSession,
  from: QuotaSource,
  to: QuotaSource,
  nodes: QuotaNode[],
  confirmed = false,
): Move {
  if (to.id === session.source) return { ok: false, reason: "same" };
  const node = nodes.find((n) => n.key === session.nodeKey);
  const runner = node?.agents.find((a) => a.id === session.agent);
  if (!node || !runner) return { ok: false, reason: "unusable" };
  if (to.agent !== from.agent && !confirmed) return { ok: false, reason: "otherAgent" };
  const keep =
    to.agent === from.agent && plan(from, nodes) && plan(to, nodes)
      ? { model: session.model, effort: session.effort }
      : { model: "", effort: "" };
  // A restricted agent uses its own sign-in or its Node's providers alone.
  const bridged = (bridge: { node: string; engine: string; engineProvider: string }): Move => {
    if (runner.restrictions?.restricted) return { ok: false, reason: "fixed" };
    if (usersOf({ kind: ProviderKind.BRIDGE, dialects: [] }, [runner]).length === 0)
      return { ok: false, reason: "unusable" };
    return { ok: true, bridge, ...keep };
  };
  const ref = to.ref;
  switch (ref.kind) {
    case "own": {
      if (ref.node === node.node && ref.agent === session.agent)
        return { ok: true, provider: "", ...keep };
      const there = nodes.find((n) => n.node === ref.node)?.agents.find((a) => a.id === ref.agent);
      if (!mayBridge(there)) return { ok: false, reason: "notLent" };
      return bridged({ node: ref.node, engine: ref.agent, engineProvider: "" });
    }
    case "provider": {
      const p = node.providers.find((p) => p.id === ref.provider);
      if (ref.agent !== session.agent || !p || usersOf(p, [runner]).length === 0)
        return { ok: false, reason: "unusable" };
      return { ok: true, provider: p.id, ...keep };
    }
    case "exit":
      return bridged({
        node: `exit:${ref.exit}`,
        engine: ref.engine,
        engineProvider: ref.engineProvider,
      });
  }
}

// confirms says whether a move from one source to another needs
// confirming: another agent's models would answer its turns.
export const confirms = (from: QuotaSource, to: QuotaSource): boolean => from.agent !== to.agent;

// targets are the sources session can move to, any agent's: another
// agent's with confirm.
export function targets(
  session: QuotaSession,
  from: QuotaSource,
  tabs: QuotaTab[],
  nodes: QuotaNode[],
): QuotaSource[] {
  return tabs
    .flatMap((t) => t.sources)
    .filter((to) => move(session, from, to, nodes, confirms(from, to)).ok);
}
