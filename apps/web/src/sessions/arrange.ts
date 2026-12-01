// The sidebar's lists as the user arranges them: an id is a Node's key
// (64 hex digits) and its own id, scoped.

const nodeOf = (scoped: string) => scoped.slice(0, 64);
const ownId = (scoped: string) => scoped.slice(65);

// movedBefore is list with id moved to just before before; with none, to
// just after after, or to the end. Where neither is in list, it is list.
export function movedBefore(
  list: readonly string[],
  id: string,
  before: string | undefined,
  after?: string,
): string[] {
  const rest = list.filter((x) => x !== id);
  const at =
    before !== undefined
      ? rest.indexOf(before)
      : after !== undefined
        ? rest.indexOf(after) + 1
        : rest.length;
  if (at < 0 || (before === undefined && after !== undefined && at === 0)) return [...list];
  return [...rest.slice(0, at), id, ...rest.slice(at)];
}

// byNode groups what each Node is to be told, in order.
function byNode<T>(ids: readonly string[], place: (id: string, rank: bigint) => T) {
  const out = new Map<string, T[]>();
  ids.forEach((id, i) => {
    const node = nodeOf(id);
    out.set(node, [...(out.get(node) ?? []), place(ownId(id), BigInt(i + 1))]);
  });
  return out;
}

// sessionPlaces ranks the conversations of a list in order, from 1, pinned
// or not as the list is: by the Node each is on.
export const sessionPlaces = (order: readonly string[]) =>
  byNode(order, (sessionId, rank) => ({ sessionId, rank }));

// unpinnedPlace takes conversation id out of the pinned ones, to the top of
// its own list, by when it started, as one never placed.
export const unpinnedPlace = (id: string) =>
  new Map([[nodeOf(id), [{ sessionId: ownId(id), pinned: false }]]]);

// projectPlaces ranks the projects in order, from 1, by the Node each is
// on, with its path there.
export const projectPlaces = (order: readonly string[]) =>
  byNode(order, (path, rank) => ({ path, rank }));

// ranked orders a list as the user placed it: those never placed first,
// as they come, then the placed by rank.
export function ranked<T>(items: readonly T[], rank: (item: T) => bigint): T[] {
  const unplaced = items.filter((item) => rank(item) === 0n);
  const placed = items
    .filter((item) => rank(item) !== 0n)
    .sort((a, b) => (rank(a) < rank(b) ? -1 : rank(a) > rank(b) ? 1 : 0));
  return [...unplaced, ...placed];
}

// SidebarLists are the sidebar's conversations as they show, by scoped id,
// the top of each list: the pinned, each project's, and those in no
// project.
export type SidebarLists = {
  pinned: { id: string }[];
  loose: { id: string }[];
  conversationsOf: { conversations: { id: string }[] }[];
};

// conversationPlaces are the places a conversation's move in its own list
// gives, by Node: the pinned for one pinned, its project's or those in no
// project otherwise, ranked as they now are. Pinning is not a move's.
export function conversationPlaces(
  move: { conversation: string; before?: string; after?: string },
  lists: SidebarLists,
): Map<string, { sessionId: string; rank: bigint }[]> {
  const id = move.conversation;
  const has = (list: { id: string }[]) => list.some((c) => c.id === id);
  const own = has(lists.pinned)
    ? lists.pinned
    : (lists.conversationsOf.find((p) => has(p.conversations))?.conversations ??
      (has(lists.loose) ? lists.loose : []));
  const place = move.before ?? move.after;
  if (place !== undefined && !own.some((c) => c.id === place)) return new Map();
  return sessionPlaces(
    movedBefore(
      own.map((c) => c.id),
      id,
      move.before,
      move.after,
    ),
  );
}
