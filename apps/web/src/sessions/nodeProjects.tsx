import { mergeSessions, scopedId, sessionUri } from "@vandra/app";
import type { NodeClient } from "../node/nodes.ts";
import { MaskedText, MaskedTitle } from "../shared/Masked.tsx";
import { maskFolder, maskText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { agentIcon } from "./agentIcon.tsx";
import { NodeMark } from "./NodeLabel.tsx";
import type { NodeModel } from "./nodeModels.ts";
import {
  conversationOf,
  emptiedByNesting,
  inLists,
  nestUnder,
  placeChildren,
  projectsOf,
  sessionHeading,
  waitingSessions,
} from "./projects.ts";
import { type SessionEdge, sessionParents } from "./sessionEdges.ts";
import { subagentOfRow, subagentRows, withSubagents } from "./subagents.ts";

// nodeProjects merges every Node's sessions and projects. Directories known
// only from the agents' own history are left out unless withHistory. Where
// there are several Nodes, a project on another than here, and any loose
// conversation on it, is marked with its machine.
export function nodeProjects(
  nodes: NodeClient[],
  models: Map<string, NodeModel>,
  {
    network,
    here,
    withHistory = false,
    masked = false,
  }: {
    network: Uint8Array;
    here?: string;
    withHistory?: boolean;
    masked?: boolean;
  },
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
  // Resolve canonical URIs within the owning Node before filtering archives.
  // A matching session ID on another Network or Node cannot own this branch.
  const uris = new Map<string, string>();
  const edges: SessionEdge[] = [];
  for (const { node, rows } of sources) {
    if (!node.node) continue;
    const local = new Map<string, string>();
    for (const row of rows) {
      const uri = sessionUri(network, node.node, row.id);
      const id = scopedId(node.key, row.id);
      local.set(uri, id);
      uris.set(id, uri);
    }
    for (const row of rows) {
      const owner = local.get(row.parent);
      if (owner) edges.push({ type: "parent", from: scopedId(node.key, row.id), to: owner });
    }
  }
  const conversation = (key: string, id: string) => {
    const source = byId.get(scopedId(key, id))!;
    const waiting = waitingByNode.get(key)!;
    const row = conversationOf(source.row, waiting, masked);
    return {
      ...row,
      ...(masked ? { titleContent: <MaskedTitle {...sessionHeading(source.row)} /> } : {}),
      id: source.id,
      foldKey: uris.get(source.id),
    };
  };
  const listed = sources
    .flatMap(({ node, rows, history, projects }) => {
      const waiting = waitingSessions(models.get(node.key)!.requests);
      const remote = multi && node.key !== here;
      return projectsOf(rows, waiting, projects, withHistory ? history : undefined).map(
        (project) => {
          const row = projects.find((p) => p.path === project.path);
          return {
            ...project,
            id: scopedId(node.key, project.id),
            ...(remote ? { mark: <NodeMark node={node} /> } : {}),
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
  const parents = sessionParents(edges);
  const nested = nestUnder(
    lists,
    (id) => parents.get(id),
    (id) => order.get(id)!,
  );
  // One nested under a starter in another project names its own, on the
  // second line the sidebar gives it, before where it runs.
  const placeOf = new Map(listed.flatMap((p) => p.conversations.map((c) => [c.id, p.id])));
  const nameOf = new Map(
    listed.map((p) => [p.id, masked ? maskFolder(folderName(p.path), p.path) : folderName(p.path)]),
  );
  const placed = nested.map((rows) =>
    placeChildren(
      rows,
      (id) => placeOf.get(id) ?? "",
      (row, place) => {
        const name = nameOf.get(place) ?? t("draft.none");
        const where = row.description;
        return {
          ...row,
          detail:
            where === undefined ? (
              name
            ) : typeof where === "string" ? (
              `${name} · ${where}`
            ) : (
              <>
                {name} · {where}
              </>
            ),
        };
      },
    ),
  );
  // And under each its agent's own subagents, as its Node lists them.
  const subagentsOf = (id: string) => {
    const row = byId.get(id)?.row;
    if (!row?.subagents.length) return [];
    const subs = subagentRows(row, id, agentIcon(row.agent));
    if (!masked) return subs;
    return subs.map((sub) => ({
      ...sub,
      title: maskText(sub.title),
      titleContent: <MaskedText value={sub.title} />,
    }));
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
  const withOwn = placed.map((rows) => withSubagents(rows, subagentsOf, at));
  const projects = listed.flatMap(({ added, ...p }, i) =>
    withHistory || !emptiedByNesting(p.conversations, withOwn[i]!, added)
      ? [{ ...p, conversations: withOwn[i]! }]
      : [],
  );
  const loose = withOwn.at(-1)!.map((row) => {
    const source = byId.get(row.id);
    return source && multi && source.node.key !== here
      ? { ...row, mark: <NodeMark node={source.node} /> }
      : row;
  });
  return { sessions, projects, loose, parents };
}

// folderName is a project's name: its directory's.
const folderName = (path: string) =>
  path
    .split(/[\\/]+/)
    .filter(Boolean)
    .at(-1) ?? path;
