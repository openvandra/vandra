import { create } from "@bufbuild/protobuf";
import {
  type Agent,
  AgentSchema,
  type Engine,
  limitsId,
  type Model,
  type Provider,
  ProviderKind,
  ProviderSchema,
} from "@vandra/app";
import type { PlanLimits } from "./planLimits.ts";
import { agentDisplayName } from "./vendor.ts";

// A bridge reaches an agent on a machine of the Network, this one too:
// its own sign-in, or one of that machine's providers it can use.
export interface Bridge {
  // node is the machine's Node id, as bridges name it.
  node: string;
  engine: string;
  // engineProvider is the machine's provider; empty is the agent's own
  // sign-in.
  engineProvider: string;
}

// bridgeOf is the bridge a session's provider is, if it is one.
export function bridgeOf(providers: Provider[], provider: string): Bridge | undefined {
  const p = providers.find((p) => p.id === provider);
  if (p?.kind !== ProviderKind.BRIDGE) return undefined;
  return {
    node: p.exitId ? `exit:${p.exitId}` : p.node,
    engine: p.engine,
    engineProvider: p.engineProvider,
  };
}

// bridgeLimits is what the answering machine saw of a bridge's plan: its
// agent's own sign-in's, or its account's; nothing for an endpoint.
export const bridgeLimits = (limits: PlanLimits, bridge: Bridge) =>
  limits.get(limitsId(bridge.engineProvider, bridge.engine));

// A bridge's model in the picker: its machine, then its agent and model as
// the picker names an agent's own.
const MACHINE = "\u0003";
export const bridgePick = (node: string, id: string) => `${node}${MACHINE}${id}`;
export function fromBridgePick(id: string): { node: string; rest: string } | undefined {
  const at = id.indexOf(MACHINE);
  return at < 0 ? undefined : { node: id.slice(0, at), rest: id.slice(at + 1) };
}

// bridgeName names a bridge as the picker's button says it: its machine,
// its agent and, if any, the machine's provider.
export const bridgeName = (machine: string, engine: string, provider?: string) =>
  [machine, engine, provider].filter(Boolean).join(" · ");

// engineSources are an engine as the picker lists an agent: the agent
// with its catalog and own-sign-in availability, and the providers it can
// answer with. An older Node gives no catalog and, its own sign-in off, no
// models: it can borrow names from `known` for the IDs it does list. A
// provider listing none inherits only the models from the answering Node.
export function engineSources(
  engine: Engine,
  known?: Agent,
): { agent: Agent; providers: Provider[] } {
  const listed = engine.catalog.length > 0 ? engine.catalog : engine.models;
  const canName = listed.length === 0 && engine.providers.every((p) => p.models.length > 0);
  const ids = new Set(engine.providers.flatMap((p) => p.models));
  const catalog = canName ? (known?.models.filter((m) => ids.has(m.id)) ?? []) : listed;
  const named = new Set(catalog.map((m) => m.id).filter(Boolean));
  const inherited = (ids: string[]) =>
    engine.catalog.length === 0 && ids.length === named.size && ids.every((id) => named.has(id));
  return {
    agent: create(AgentSchema, {
      id: engine.agent,
      name: engine.name,
      models: catalog,
      ownOff: engine.models.length === 0,
    }),
    providers: engine.providers.map((p) =>
      create(ProviderSchema, {
        id: p.id,
        name: p.name,
        kind: p.kind,
        // Through whichever dialect: the answering agent speaks its own.
        models: {
          [engine.agent]: {
            ids: inherited(p.models) ? [] : p.models.toSorted((a, b) => a.localeCompare(b)),
          },
        },
      }),
    ),
  };
}

// bridgeModel uses only the answering machine's offer, never a local catalog.
export function bridgeModel(
  machines: { node: string; engines: Engine[]; agents?: Agent[] }[],
  bridge: Bridge,
  model: string,
): Model | undefined {
  const machine = machines.find((m) => m.node === bridge.node);
  const engine = machine?.engines.find((e) => e.agent === bridge.engine);
  if (!engine)
    return bridge.engineProvider
      ? undefined
      : machine?.agents?.find((a) => a.id === bridge.engine)?.models.find((m) => m.id === model);
  if (bridge.engineProvider) return undefined;
  return engine.models.find((m) => m.id === model);
}

// accountName is a label that reads as the agent's name, such as
// "Claude Max". A provider's sign-in, alone or in a list, is the
// account's detail, not a name: using it would hide the agent behind it.
export function accountName(agent: Agent): string | undefined {
  const label = agent.account?.label;
  if (!label || label.includes(", ") || /\s+\((API key|sign-in)\)$/.test(label)) return undefined;
  return label;
}

// bridgeSource names a bridge's agent, source and model as its machine's
// mirror on this device does, where it has them: what the picker shows
// before the machine has said what it offers. An agent's own default is
// the model it stands for there; a provider's is no model of its own.
export function bridgeSource(
  bridge: Bridge,
  model: string,
  machine?: { agents?: Agent[] | undefined; providers?: Provider[] | undefined },
): { agent?: string | undefined; provider?: string | undefined; model?: string | undefined } {
  const agent = machine?.agents?.find((a) => a.id === bridge.engine);
  const agentLabel = agent ? agentDisplayName(agent) : undefined;
  if (bridge.engineProvider) {
    const provider = machine?.providers?.find((p) => p.id === bridge.engineProvider);
    return { agent: agentLabel || undefined, provider: provider?.name || undefined };
  }
  const named = agent?.models.find((m) => m.id === model);
  return {
    agent: agentLabel || undefined,
    provider: agent && (accountName(agent) || agentLabel),
    model: (model ? named?.name : named?.standsFor) || undefined,
  };
}
