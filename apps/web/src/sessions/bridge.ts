import { create } from "@bufbuild/protobuf";
import {
  type Agent,
  AgentSchema,
  type Engine,
  type Provider,
  ProviderKind,
  ProviderSchema,
} from "@vandra/app";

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
  return { node: p.node, engine: p.engine, engineProvider: p.engineProvider };
}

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
// answer with. Older Nodes supply only models available through their sign-in.
export function engineSources(engine: Engine): { agent: Agent; providers: Provider[] } {
  return {
    agent: create(AgentSchema, {
      id: engine.agent,
      name: engine.name,
      models: engine.catalog?.length ? engine.catalog : engine.models,
      ownOff: engine.models.length === 0,
    }),
    providers: engine.providers.map((p) =>
      create(ProviderSchema, {
        id: p.id,
        name: p.name,
        kind: p.kind,
        // Through whichever dialect: the answering agent speaks its own.
        models: { [engine.agent]: { ids: p.models.toSorted((a, b) => a.localeCompare(b)) } },
      }),
    ),
  };
}
