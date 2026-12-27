import type { Project } from "@vandra/app";
import type { ConversationStatusMarkStatus as ConversationStatus } from "agentui/native";
import { type ConversationRow, costLabel } from "./conversationRows.ts";

export type HomeProject = {
  path: string;
  name: string;
  active: number;
  cost: string;
  status?: ConversationStatus;
};

const pressing: ConversationStatus[] = ["waiting", "error", "running"];

// homeProjects are a machine's saved projects, the latest active first,
// each with what its conversations cost and the most pressing of their
// states, as web's machine page lists them.
export function homeProjects(
  projects: readonly Project[],
  rows: readonly ConversationRow[],
  query: string,
): HomeProject[] {
  const text = query.trim().toLowerCase();
  const byPath = new Map<string, ConversationRow[]>();
  for (const row of rows) {
    if (row.session.scratch || row.session.home) continue;
    const path = row.session.checkout || row.session.cwd;
    const held = byPath.get(path);
    if (held) held.push(row);
    else byPath.set(path, [row]);
  }
  return projects
    .filter((project) => !project.hidden)
    .map((project) => {
      const own = byPath.get(project.path) ?? [];
      const priced = own.filter((row) => row.cost !== undefined);
      const cost = priced.reduce((sum, row) => sum + row.cost!, 0);
      return {
        path: project.path,
        name: project.path.split(/[\\/]/).filter(Boolean).at(-1) || project.path,
        active: own.reduce((at, row) => Math.max(at, row.active), Number(project.addedMs)),
        cost: priced.length
          ? (costLabel({ ...priced[0]!, cost, unpriced: own.some((row) => row.unpriced) }) ?? "")
          : "",
        status: pressing.find((status) => own.some((row) => row.status === status)),
      };
    })
    .filter((project) => `${project.name}\n${project.path}`.toLowerCase().includes(text))
    .sort((a, b) => b.active - a.active);
}
