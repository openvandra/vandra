import { type NodeRow, type Session, scopedId, sessionUri } from "@vandra/app";
import { projectNames } from "@/components/agent-app/project-picker";
import type { ComposerSuggestion } from "@/components/composer";
import type { NodeEntry } from "../node/nodes.ts";
import { t } from "../shared/messages.ts";
import { agentIcon } from "./agentIcon.tsx";
import { relative } from "./PastSessions.tsx";
import { inLists, projectDir, sessionTitle } from "./projects.ts";
import { conversationTag } from "./refMentions.ts";

// A conversation that can be mentioned, on any Node the client mirrors.
export type MentionConversation = {
  // id is scoped by its Node, as the lists' ids are.
  id: string;
  uri: string;
  title: string;
  agent: string;
  // project is its project's name, "" in none.
  project: string;
  machine: string;
  active: number;
};

// With nothing typed only the latest few are offered; typing finds more.
export const latestLimit = 5;
export const matchLimit = 8;

// mentionConversations lists the listed sessions of Nodes whose roster id is
// known, as their URIs need it.
export function mentionConversations(
  network: Uint8Array,
  nodes: readonly NodeEntry[],
  sessions: readonly (NodeRow<Session> & { active: bigint })[],
  projects: readonly { id: string; path: string }[],
): MentionConversation[] {
  const names = projectNames([...projects]);
  const byKey = new Map(nodes.map((n) => [n.key, n]));
  return sessions.flatMap(({ id, node, row, active }) => {
    const entry = byKey.get(node.key);
    if (!entry?.node || !inLists(row)) return [];
    const dir = projectDir(row);
    return [
      {
        id,
        uri: sessionUri(network, entry.node, row.id),
        title: sessionTitle(row),
        agent: row.agent,
        project:
          row.scratch || row.home
            ? ""
            : (names.get(scopedId(node.key, dir))?.name ?? dir.split(/[\\/]/).at(-1) ?? dir),
        machine: entry.name,
        active: Number(active),
      },
    ];
  });
}

// conversationItems offers the conversations matching query by title,
// project or machine, the latest first, but the one being written in.
export function conversationItems(
  conversations: readonly MentionConversation[],
  query: string,
  exclude?: string,
  now = Date.now(),
): ComposerSuggestion[] {
  const q = query.toLowerCase();
  const has = (s: string) => s.toLowerCase().includes(q);
  return conversations
    .filter(
      (c) => c.id !== exclude && (q === "" || has(c.title) || has(c.project) || has(c.machine)),
    )
    .sort((a, b) => b.active - a.active)
    .slice(0, q === "" ? latestLimit : matchLimit)
    .map((c) => {
      const lower = c.title.toLowerCase();
      const at = q === "" ? -1 : lower.indexOf(q);
      // The label is marked by character, not by UTF-16 unit.
      const start = Array.from(lower.slice(0, at)).length;
      return {
        id: conversationTag(c) || c.uri,
        label: c.title,
        description: c.project ? `${c.project} · ${c.machine}` : c.machine,
        ...(c.active > 0 ? { detail: relative(c.active, now) } : {}),
        icon: agentIcon(c.agent),
        group: t("mentions.conversations"),
        highlight: at < 0 ? [] : Array.from(q, (_, i) => start + i),
      };
    });
}
