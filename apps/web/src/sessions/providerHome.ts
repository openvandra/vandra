import { sha256 } from "@noble/hashes/sha2.js";
import { encode, type Provider, ProviderKind } from "@vandra/app";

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

// movedId is the id provider id takes moved to node: the same on every
// attempt, so that a move tried again, after any reload, saves over the
// copy an earlier attempt left there instead of adding another.
export const movedId = (id: string, node: string): string =>
  encode(sha256(new TextEncoder().encode(`${id}\n${node}`)).subarray(0, 16));

export type Outcome = { accepted: true } | { accepted: false; message: string };

// SaveIO is how a save reaches the Nodes; reachable is asked when a
// command is about to be sent, not when the save began.
export type SaveIO = {
  reachable: (node: string) => boolean;
  save: (node: string, p: { id: string; local: boolean }) => Promise<Outcome>;
  remove: (node: string, id: string) => Promise<Outcome>;
};

// Failure is why a save did not happen: its Node rejected it or could not
// be reached.
export type Failure = { rejected: string } | { unreachable: string };

export type SaveResult = { ok: true; id: string } | { ok: false; failure: Failure };

// saveAs saves provider id as plan says. A move saves it on its new
// machine under movedId, then deletes it on its old machine if that can
// still be reached: a command to a Node out of reach would wait to be
// sent, maybe long after. Half done, it is finished by moving again. Any
// save also deletes, before the old copy, what moves half done left on
// other machines than the one it is saved on, which nodes say they hold.
export async function saveAs(
  plan: SavePlan,
  id: string,
  nodes: HomeNode[],
  io: SaveIO,
): Promise<SaveResult> {
  if (plan.kind === "unreachable") return { ok: false, failure: { unreachable: plan.node } };
  const send = async (node: string, run: () => Promise<Outcome>): Promise<SaveResult> => {
    if (!io.reachable(node)) return { ok: false, failure: { unreachable: node } };
    const out = await run();
    return out.accepted ? { ok: true, id } : { ok: false, failure: { rejected: out.message } };
  };
  const to = plan.kind === "save" ? plan.via : plan.to;
  const saved =
    plan.kind === "save"
      ? await send(to, () => io.save(to, { id, local: plan.local }))
      : await send(to, () => io.save(to, { id: movedId(id, to), local: true }));
  if (!saved.ok) return saved;
  for (const n of nodes) {
    const left = movedId(id, n.key);
    if (plan.kind === "move" && n.key === to) continue;
    if (!n.holds.has(left)) continue;
    const out = await send(n.key, () => io.remove(n.key, left));
    if (!out.ok) return out;
  }
  if (plan.kind === "save") return saved;
  const out = await send(plan.from, () => io.remove(plan.from, id));
  return out.ok ? { ok: true, id: movedId(id, to) } : out;
}
