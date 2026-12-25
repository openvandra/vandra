import { create } from "@bufbuild/protobuf";
import { type Agent, type Provider, ProviderKind, ProviderMoveSourceSchema } from "@vandra/app";

// HomeNode is a machine of the Network as a provider can be kept on it.
export type HomeNode = {
  key: string;
  node?: string | undefined;
  name: string;
  reachable: boolean;
  // holds are the ids of the providers its Node has.
  holds: ReadonlySet<string>;
  locals: ReadonlyMap<string, Pick<Provider, "updatedMs" | "keyVersion">>;
};

// Home is where a provider is kept: on every machine, or on one alone.
export type Home = { all: true } | { node: string };

export const everywhere: Home = { all: true };

// NetworkProviders are the providers of every machine, each once, and the
// machine each local one is kept on.
export type NetworkProviders = { providers: Provider[]; owners: ReadonlyMap<string, string> };

// networkProviders gathers each Node's providers: a local one with the
// Node that keeps it, before any copy another Node still has of it from
// when it was shared; a shared one once, the selected Node's copy first.
// Bridges are their own Node's.
export function networkProviders(
  byNode: [key: string, providers: Provider[]][],
  selected: string,
): NetworkProviders {
  const owners = new Map<string, string>();
  const seen = new Map<string, Provider>();
  const ordered = byNode.toSorted(([a], [b]) => Number(b === selected) - Number(a === selected));
  for (const local of [true, false])
    for (const [key, providers] of ordered)
      for (const p of providers) {
        if (p.local !== local || seen.has(p.id)) continue;
        if (p.kind === ProviderKind.BRIDGE && key !== selected) continue;
        seen.set(p.id, p);
        if (local) owners.set(p.id, key);
      }
  return { providers: [...seen.values()], owners };
}

// agentAccountMachines lists the machines that support local accounts for agentId.
export function agentAccountMachines<M extends { key: string; agents?: Agent[] }>(
  machines: M[],
  agentId: string,
): M[] {
  if (!agentId) return [];
  return machines.filter((m) => m.agents?.some((a) => a.id === agentId && a.agentAccounts));
}

// resolveAgentAccountHome picks the target machine for a new local agent
// account: keeps chosen if it is still in eligible (so late-arriving machines
// never override an explicit valid pick), otherwise falls back to selected if
// eligible, else the first eligible machine, or undefined when none is
// eligible.
export function resolveAgentAccountHome(
  eligible: { key: string }[],
  chosen: Home | undefined,
  selected: string,
): { node: string } | undefined {
  if (eligible.length === 0) return undefined;
  if (chosen && "node" in chosen && eligible.some((m) => m.key === chosen.node)) {
    return { node: chosen.node };
  }
  if (eligible.some((m) => m.key === selected)) return { node: selected };
  return { node: eligible[0]!.key };
}

// homeOf is where provider id is kept now.
export const homeOf = (owners: ReadonlyMap<string, string>, id: string | undefined): Home => {
  const node = id === undefined ? undefined : owners.get(id);
  return node === undefined ? everywhere : { node };
};

// SavePlan is how a provider is saved where it is to be kept:
// - save: by the Node at via, local or shared;
// - move: kept on one machine, to be kept on another, whose Node never
//   receives the key from the first: saved under a new id on to
//   with the key entered again, then deleted on from;
// - unreachable: node, whose Node must save it, cannot be reached.
export type SavePlan =
  | { kind: "save"; via: string; local: boolean; needsKey: boolean }
  | { kind: "move"; from: string; to: string; needsKey: true }
  | { kind: "unreachable"; node: string };

// savePlan is how provider id, kept at from (none for a new one), is saved
// to be kept at to. A shared one is saved through the selected machine's
// Node if it can be reached, else through another that has it.
export function savePlan(
  id: string | undefined,
  from: Home,
  to: Home,
  selected: string,
  nodes: HomeNode[],
): SavePlan {
  const node = (key: string) => nodes.find((n) => n.key === key);
  const unreachable = (key: string): SavePlan | undefined =>
    node(key)?.reachable ? undefined : { kind: "unreachable", node: key };
  const holds = (key: string) => id !== undefined && node(key)?.holds.has(id) === true;
  if ("node" in from) {
    if ("node" in to && to.node !== from.node)
      return (
        unreachable(from.node) ??
        unreachable(to.node) ?? { kind: "move", from: from.node, to: to.node, needsKey: true }
      );
    return (
      unreachable(from.node) ?? {
        kind: "save",
        via: from.node,
        local: "node" in to,
        needsKey: false,
      }
    );
  }
  if ("node" in to)
    return (
      unreachable(to.node) ?? { kind: "save", via: to.node, local: true, needsKey: !holds(to.node) }
    );
  const via = [node(selected), ...nodes].find(
    (n) => n?.reachable && (id === undefined || n.holds.has(id)),
  );
  if (!via) return { kind: "unreachable", node: selected };
  return { kind: "save", via: via.key, local: false, needsKey: !holds(via.key) };
}

// ownerName names the machine provider id is kept on alone, if it is.
export function ownerName(
  machines: { key: string; name: string }[],
  owners: ReadonlyMap<string, string>,
  id: string,
): string | undefined {
  const key = owners.get(id);
  return key === undefined ? undefined : (machines.find((m) => m.key === key)?.name ?? key);
}

// fetchVia is the machine whose Node lists the models of a provider saved
// as plan says, the one that saves it, and whether that Node holds the
// provider, to ask with the key it keeps; none while that machine cannot
// be reached.
export function fetchVia(
  plan: SavePlan,
  id: string,
  nodes: HomeNode[],
): { node: string; holds: boolean } | undefined {
  if (plan.kind === "unreachable") return undefined;
  // A move asks with the key entered: what its destination may hold under
  // the old id is not the key moved.
  if (plan.kind === "move") return { node: plan.to, holds: false };
  return { node: plan.via, holds: nodes.find((n) => n.key === plan.via)?.holds.has(id) === true };
}

export type Outcome = { accepted: true } | { accepted: false; message: string };

// SaveIO is how a save reaches the Nodes; reachable is asked when a
// command is about to be sent, not when the save began.
export type SaveIO = {
  newId: () => string;
  reachable: (node: string) => boolean;
  save: (
    node: string,
    p: {
      id: string;
      local: boolean;
      movedFrom?: string;
      moveSource?: NonNullable<Provider["moveSource"]>;
    },
  ) => Promise<Outcome>;
};

// Failure is why a save did not happen: its Node rejected it or could not
// be reached.
export type Failure = { rejected: string } | { unreachable: string };

export type SaveResult = { ok: true; id: string } | { ok: false; failure: Failure };

// saveAs creates a distinct destination copy on a machine move. Its source
// revision is kept for the destination Node to finish cleanup.
export async function saveAs(
  plan: SavePlan,
  id: string,
  nodes: HomeNode[],
  io: SaveIO,
): Promise<SaveResult> {
  if (plan.kind === "unreachable") return { ok: false, failure: { unreachable: plan.node } };
  const to = plan.kind === "save" ? plan.via : plan.to;
  const dest = plan.kind === "move" ? io.newId() : id;
  const source = plan.kind === "move" ? nodes.find((n) => n.key === plan.from) : undefined;
  const origin = source
    ? { node: source.node ?? "", id, revision: source.locals.get(id) }
    : undefined;
  const send = async (node: string, run: () => Promise<Outcome>): Promise<SaveResult> => {
    if (!io.reachable(node)) return { ok: false, failure: { unreachable: node } };
    const out = await run();
    return out.accepted
      ? { ok: true, id: dest }
      : { ok: false, failure: { rejected: out.message } };
  };
  const saved = await send(to, () =>
    io.save(to, {
      id: dest,
      local: plan.kind === "move" || plan.local,
      ...(origin ? { moveSource: create(ProviderMoveSourceSchema, origin) } : {}),
      ...(plan.kind === "move" && nodes.find((n) => n.key === to)?.holds.has(id)
        ? { movedFrom: id }
        : {}),
    }),
  );
  if (!saved.ok) return saved;
  return { ok: true, id: dest };
}
