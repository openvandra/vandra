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

// Moved is a move whose destination saved the provider under moved, its
// source not yet having deleted it: a retry saves under moved again.
export type Moved = { from: string; to: string; id: string; moved: string };

export type Outcome = { accepted: true } | { accepted: false; message: string };

// SaveIO is how a save reaches the Nodes; reachable is asked when a
// command is about to be sent, not when the save began.
export type SaveIO = {
  reachable: (node: string) => boolean;
  save: (node: string, p: { id: string; local: boolean }) => Promise<Outcome>;
  remove: (node: string, id: string) => Promise<Outcome>;
  newId: () => string;
};

// Failure is why a save did not happen: its Node rejected it, could not be
// reached, or a move to moving is half done and is to be finished first.
export type Failure = { rejected: string } | { unreachable: string } | { moving: string };

export type SaveResult =
  | { ok: true; id: string }
  | {
      ok: false;
      failure: Failure;
      // moved is set while a move is half done.
      moved?: Moved;
    };

// saveAs saves provider id as plan says. A move saves it on its new
// machine, then deletes it on its old machine if that can still be
// reached: a command to a Node out of reach would wait to be sent, maybe
// long after. A move left half done, pending, is finished by the same
// move, under the id it saved; until then nothing else is saved, and it
// stays pending whatever fails, so that no second copy is made.
export async function saveAs(
  plan: SavePlan,
  id: string,
  pending: Moved | undefined,
  io: SaveIO,
): Promise<SaveResult> {
  const kept = pending?.id === id ? { moved: pending } : {};
  if (plan.kind === "unreachable")
    return { ok: false, failure: { unreachable: plan.node }, ...kept };
  if (pending?.id === id && !(plan.kind === "move" && plan.to === pending.to))
    return { ok: false, failure: { moving: pending.to }, moved: pending };
  const send = async (node: string, run: () => Promise<Outcome>) =>
    io.reachable(node) ? await run() : { accepted: false as const, unreachable: node };
  if (plan.kind === "save") {
    const out = await send(plan.via, () => io.save(plan.via, { id, local: plan.local }));
    return out.accepted ? { ok: true, id } : { ok: false, failure: failureOf(out) };
  }
  const moved: Moved = kept.moved ?? { from: plan.from, to: plan.to, id, moved: io.newId() };
  const saved = await send(plan.to, () => io.save(plan.to, { id: moved.moved, local: true }));
  if (!saved.accepted) return { ok: false, failure: failureOf(saved), ...kept };
  const out = await send(plan.from, () => io.remove(plan.from, id));
  return out.accepted
    ? { ok: true, id: moved.moved }
    : { ok: false, failure: failureOf(out), moved };
}

// undoMove removes the copy a half-done move saved, leaving the provider
// where it was; the move stays pending if that fails.
export async function undoMove(
  pending: Moved,
  io: Pick<SaveIO, "reachable" | "remove">,
): Promise<{ ok: true } | { ok: false; failure: Failure }> {
  if (!io.reachable(pending.to)) return { ok: false, failure: { unreachable: pending.to } };
  const out = await io.remove(pending.to, pending.moved);
  return out.accepted ? { ok: true } : { ok: false, failure: failureOf(out) };
}

const failureOf = (
  out: { accepted: false; message: string } | { accepted: false; unreachable: string },
) => ("unreachable" in out ? { unreachable: out.unreachable } : { rejected: out.message });
