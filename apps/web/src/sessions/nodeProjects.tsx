import { mergeSessions, parseUri, scopedId, uriNodeId } from "@vandra/app";
import type { NodeClient } from "../node/nodes.ts";
import { agentIcon } from "./agentIcon.tsx";
import { ranked } from "./arrange.ts";
import { NodeMark, NodeName } from "./NodeLabel.tsx";
import type { NodeModel } from "./nodeModels.ts";
import {
  conversationOf,
  emptiedByNesting,
  inLists,
  nestUnder,
  projectsOf,
  waitingSessions,
} from "./projects.ts";
import { subagentOfRow, subagentRows, withSubagents } from "./subagents.ts";

// Placed is where the user put a conversation: pinned or not, and its rank.
export type Placed = { pinned: boolean; rank: bigint };

// nodeProjects merges every Node's sessions and projects. Directories known
// only from the agents' own history are left out unless withHistory. Where
// there are several Nodes, a conversation on another than here is marked
// with its machine. Each list is as the user arranged it (arrange.ts), the
// pinned conversations in a list of their own; placed and projectRanks, by
// scoped id, stand for what the Nodes have yet to say of a move just made.
export function nodeProjects(
  nodes: NodeClient[],
  models: Map<string, NodeModel>,
  {
    here,
    withHistory = false,
    placed,
    projectRanks,
  }: {
    here?: string;
    withHistory?: boolean;
    placed?: ReadonlyMap<string, Placed>;
    projectRanks?: ReadonlyMap<string, bigint>;
  } = {},
) {
  const sources = nodes.flatMap(({ entry }) => {
    const model = models.get(entry.key);
    return model
      ? [
          {
            node: entry,
            rows: model.sessions,
            history: model.history,
            projects: model.projects,
            usage: [...model.usage.values()],
          },
        ]
      : [];
  });
  const sessions = mergeSessions(sources);
  // Projects keep to their names; conversations to when each started,
  // newest first. Neither moves as an agent works.
  const started = sessions.toSorted(
    (a, b) =>
      (a.row.createdMs > b.row.createdMs ? -1 : a.row.createdMs < b.row.createdMs ? 1 : 0) ||
      a.id.localeCompare(b.id),
  );
  const order = new Map(started.map(({ id }, i) => [id, i]));
  const placeOf = (id: string): Placed => {
    const row = byId.get(id)?.row;
    return placed?.get(id) ?? { pinned: row?.pinned ?? false, rank: row?.rank ?? 0n };
  };
  // A list of conversations as the user arranged it.
  const arranged = <T extends { id: string }>(list: T[]) =>
    ranked(
      list.toSorted((a, b) => order.get(a.id)! - order.get(b.id)!),
      (c) => placeOf(c.id).rank,
    );
  const multi = nodes.length > 1;
  const byId = new Map(sessions.map((source) => [source.id, source]));
  const waitingByNode = new Map(
    [...models].map(([key, model]) => [key, waitingSessions(model.requests)]),
  );
  const conversation = (key: string, id: string) => {
    const source = byId.get(scopedId(key, id))!;
    const waiting = waitingByNode.get(key)!;
    const row = conversationOf(source.row, waiting);
    return {
      ...row,
      id: source.id,
      ...(multi && source.node.key !== here
        ? {
            mark: <NodeMark node={source.node} />,
            description: (
              <>
                <NodeName node={source.node} />
                {row.description && <> · {row.description}</>}
              </>
            ),
          }
        : {}),
    };
  };
  // A conversation started from another sits under it, where both are in
  // one list.
  const byNodeId = new Map(
    nodes.flatMap(({ entry }) => (entry.node ? [[uriNodeId(entry.node), entry.key]] : [])),
  );
  const parentOf = (id: string) => {
    const parent = byId.get(id)?.row.parent;
    if (!parent) return undefined;
    try {
      const u = parseUri(parent);
      const key = byNodeId.get(u.node);
      return u.kind === "session" && u.session && key ? scopedId(key, u.session) : undefined;
    } catch {
      return undefined;
    }
  };
  const pinnedHere = (key: string, id: string) => placeOf(scopedId(key, id)).pinned;
  const listed = ranked(
    sources
      .flatMap(({ node, rows, history, projects }) => {
        const waiting = waitingSessions(models.get(node.key)!.requests);
        // A pinned conversation is listed with the pinned, not its project's.
        const unpinned = rows.filter((row) => !pinnedHere(node.key, row.id));
        return projectsOf(unpinned, waiting, projects, withHistory ? history : undefined).map(
          (project) => {
            const id = scopedId(node.key, project.id);
            const row = projects.find((p) => p.path === project.path);
            return {
              ...project,
              id,
              rank: projectRanks?.get(id) ?? row?.rank ?? 0n,
              added: row !== undefined && !row.hidden,
              conversations: arranged(
                project.conversations.map((c) => conversation(node.key, c.id)),
              ),
            };
          },
        );
      })
      .sort(
        (a, b) =>
          folderName(a.path).localeCompare(folderName(b.path), undefined, {
            sensitivity: "base",
          }) ||
          a.path.localeCompare(b.path) ||
          a.id.localeCompare(b.id),
      ),
    (p) => p.rank,
  );
  const inList = ({ node, row }: (typeof started)[number]) =>
    inLists(row) && !pinnedHere(node.key, row.id);
  const unplaced = arranged(
    started
      .filter((s) => inList(s) && (s.row.scratch || s.row.home))
      .map(({ node, row }) => conversation(node.key, row.id)),
  );
  const pinned = arranged(
    started
      .filter(({ node, row }) => inLists(row) && pinnedHere(node.key, row.id))
      .map(({ node, row }) => conversation(node.key, row.id)),
  );
  // Each under the conversation it was started from, in whichever list.
  const nested = nestUnder(
    [...listed.map((p) => p.conversations), unplaced, pinned],
    parentOf,
    (id) => order.get(id)!,
  );
  // And under each its agent's own subagents, as its Node lists them.
  const subagentsOf = (id: string) => {
    const row = byId.get(id)?.row;
    return row?.subagents.length ? subagentRows(row, id, agentIcon(row.agent)) : [];
  };
  const startedAt = (id: string) => {
    const sub = subagentOfRow(id);
    if (!sub) return Number(byId.get(id)?.row.createdMs ?? 0n);
    return Number(
      byId.get(sub.conversation)?.row.subagents.find((s) => s.call === sub.call)?.sinceMs ?? 0n,
    );
  };
  const withOwn = nested.map((rows) => withSubagents(rows, subagentsOf, startedAt));
  const projects = listed.flatMap(({ added, rank: _, ...p }, i) =>
    withHistory || !emptiedByNesting(p.conversations, withOwn[i]!, added)
      ? [{ ...p, conversations: withOwn[i]! }]
      : [],
  );
  const loose = withOwn.at(-2)!;
  return {
    sessions,
    projects,
    loose,
    pinned: withOwn.at(-1)!,
  };
}

// folderName is a project's name: its directory's.
const folderName = (path: string) =>
  path
    .split(/[\\/]+/)
    .filter(Boolean)
    .at(-1) ?? path;
