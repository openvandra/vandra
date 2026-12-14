import { mergeSessions, parseUri, scopedId, uriNodeId } from "@vandra/app";
import type { NodeClient } from "../node/nodes.ts";
import { agentIcon } from "./agentIcon.tsx";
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
import { type SessionEdge, sessionRelations } from "./sessionEdges.ts";
import { subagentOfRow, subagentRows, withSubagents } from "./subagents.ts";

// nodeProjects merges every Node's sessions and projects. Directories known
// only from the agents' own history are left out unless withHistory. Where
// there are several Nodes, a conversation on another than here is marked
// with its machine.
export function nodeProjects(
  nodes: NodeClient[],
  models: Map<string, NodeModel>,
  {
    here,
    withHistory = false,
  }: {
    here?: string;
    withHistory?: boolean;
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
  // Projects keep to their names; conversations to when each last
  // stopped, or started if it never has, latest first: one moves up as a
  // turn ends, not while it runs.
  const latest = (row: (typeof sessions)[number]["row"]) =>
    Math.max(Number(row.stoppedMs), Number(row.createdMs));
  const started = sessions.toSorted(
    (a, b) =>
      (latest(a.row) > latest(b.row) ? -1 : latest(a.row) < latest(b.row) ? 1 : 0) ||
      a.id.localeCompare(b.id),
  );
  const order = new Map(started.map(({ id }, i) => [id, i]));
  const inOrder = <T extends { id: string }>(list: T[]) =>
    list.toSorted((a, b) => order.get(a.id)! - order.get(b.id)!);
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
  // The mirror currently supplies only the ownership edge.
  const byNodeId = new Map(
    nodes.flatMap(({ entry }) => (entry.node ? [[uriNodeId(entry.node), entry.key]] : [])),
  );
  const edges: SessionEdge[] = [];
  for (const { id, row } of sessions) {
    if (!row.parent) continue;
    try {
      const u = parseUri(row.parent);
      const key = byNodeId.get(u.node);
      if (u.kind === "session" && u.session && key)
        edges.push({ type: "parent", from: id, to: scopedId(key, u.session) });
    } catch {
      // An unresolvable owner leaves the session in its original list.
    }
  }
  const listed = sources
    .flatMap(({ node, rows, history, projects }) => {
      const waiting = waitingSessions(models.get(node.key)!.requests);
      return projectsOf(rows, waiting, projects, withHistory ? history : undefined).map(
        (project) => {
          const row = projects.find((p) => p.path === project.path);
          return {
            ...project,
            id: scopedId(node.key, project.id),
            added: row !== undefined && !row.hidden,
            conversations: inOrder(project.conversations.map((c) => conversation(node.key, c.id))),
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
    );
  const unplaced = started
    .filter(({ row }) => inLists(row) && (row.scratch || row.home))
    .map(({ node, row }) => conversation(node.key, row.id));
  const lists = [...listed.map((p) => p.conversations), unplaced];
  const { parents, dependencies } = sessionRelations(edges, lists);
  const nested = nestUnder(
    lists,
    (id) => parents.get(id),
    (id) => order.get(id)!,
  );
  // And under each its agent's own subagents, as its Node lists them.
  const subagentsOf = (id: string) => {
    const row = byId.get(id)?.row;
    return row?.subagents.length ? subagentRows(row, id, agentIcon(row.agent)) : [];
  };
  // Children by the same key: a conversation by when it last stopped, a
  // subagent by when it started.
  const at = (id: string) => {
    const sub = subagentOfRow(id);
    if (!sub) {
      const row = byId.get(id)?.row;
      return row ? Number(latest(row)) : 0;
    }
    return Number(
      byId.get(sub.conversation)?.row.subagents.find((s) => s.call === sub.call)?.sinceMs ?? 0n,
    );
  };
  const withOwn = nested.map((rows) => withSubagents(rows, subagentsOf, at));
  const projects = listed.flatMap(({ added, ...p }, i) =>
    withHistory || !emptiedByNesting(p.conversations, withOwn[i]!, added)
      ? [{ ...p, conversations: withOwn[i]! }]
      : [],
  );
  return { sessions, projects, dependencies, loose: withOwn.at(-1)! };
}

// folderName is a project's name: its directory's.
const folderName = (path: string) =>
  path
    .split(/[\\/]+/)
    .filter(Boolean)
    .at(-1) ?? path;
