import { type Provider, ProviderKind } from "@vandra/app";

// HomeNode is a machine of the Network as a provider can be kept on it.
export type HomeNode = {
  key: string;
  name: string;
  reachable: boolean;
  // holds are the ids of the providers its Node has.
  holds: ReadonlySet<string>;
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

// homeOf is where provider id is kept now.
export const homeOf = (owners: ReadonlyMap<string, string>, id: string | undefined): Home => {
  const node = id === undefined ? undefined : owners.get(id);
  return node === undefined ? everywhere : { node };
};

// SavePlan is how a provider is saved where it is to be kept:
// - save: by the Node at via, local or shared;
// - move: kept on one machine, to be kept on another, whose Node never
//   receives the key from the first: saved anew, under a new id, on to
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
