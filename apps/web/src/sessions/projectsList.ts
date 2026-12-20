import { type HourUsage, usageId } from "@vandra/app";
import { projectNames } from "@/components/agent-app/project-picker";
import type { NodeClient } from "../node/nodes.ts";
import type { NodeModel } from "./nodeModels.ts";
import { nodeProjects } from "./nodeProjects.tsx";
import { inLists, projectDir } from "./projects.ts";
import { by } from "./usage.ts";

export function projectUsage(hours: HourUsage[]) {
  return new Map(by(hours, 0, projectDir).map(({ key, spent }) => [key, spent]));
}

// The sidebar's projects and those known only from the agents' own history,
// with metadata from each one's Node. listed says the sidebar shows it.
export function projectsList(
  nodes: NodeClient[],
  models: Map<string, NodeModel>,
  hours: Map<string, HourUsage[]>,
  network: Uint8Array,
) {
  const projects = nodeProjects(nodes, models, { network, withHistory: true }).projects;
  const listed = new Set(nodeProjects(nodes, models, { network }).projects.map((p) => p.id));
  const names = projectNames(projects);
  const metadata = new Map(
    nodes.flatMap(({ entry }) => {
      const model = models.get(entry.key);
      if (!model) return [];
      const active = new Map<string, number>();
      const record = (path: string, ms: bigint) =>
        active.set(path, Math.max(active.get(path) ?? 0, Number(ms)));
      for (const p of model.projects) {
        if (!p.hidden) record(p.path, p.addedMs);
      }
      for (const s of model.sessions) {
        if (!inLists(s) || s.home || s.scratch) continue;
        record(projectDir(s), s.createdMs);
        const usage = s.native ? model.usage.get(usageId(s.agent, s.native)) : undefined;
        if (usage) record(projectDir(s), usage.updatedMs);
      }
      for (const h of model.history) {
        if (h.cwd && !h.home && !h.gone) record(projectDir(h), h.updatedMs);
      }
      return [
        [
          entry.key,
          { node: entry, active, usage: projectUsage(hours.get(entry.key) ?? []) },
        ] as const,
      ];
    }),
  );
  return projects.map((project) => {
    const node = metadata.get(project.id.slice(0, 64))!;
    const name = names.get(project.id)!;
    return {
      ...project,
      listed: listed.has(project.id),
      node: node.node,
      name: name.name,
      hint: name.hint,
      active: node.active.get(project.path) ?? 0,
      spent: node.usage.get(project.path),
    };
  });
}

export type ProjectRow = ReturnType<typeof projectsList>[number];
export type ProjectSort = "recent" | "name";

export function visibleProjects(rows: ProjectRow[], text: string, node: string, sort: ProjectSort) {
  const query = text.trim().toLocaleLowerCase();
  return rows
    .filter((row) => !node || row.node.key === node)
    .map((row) => ({ row, rank: matchRank(row, query) }))
    .filter(({ rank }) => rank < noMatch)
    .sort(
      (a, b) =>
        a.rank - b.rank ||
        (sort === "recent" ? b.row.active - a.row.active : a.row.name.localeCompare(b.row.name)) ||
        a.row.path.localeCompare(b.row.path) ||
        a.row.node.key.localeCompare(b.row.node.key),
    )
    .map(({ row }) => row);
}

const noMatch = 4;

// matchRank is how well a project matches query: by its name exactly,
// then by the start of its name, anywhere in it, then by its hint or a
// folder of its path that starts with it, as "github.com" is not "hub"'s;
// a query with a separator, by its path anywhere. A path is matched past
// the user's home directory, which every one under it shares.
function matchRank(row: ProjectRow, query: string): number {
  if (!query) return 0;
  const name = row.name.toLocaleLowerCase();
  if (name === query) return 0;
  if (name.startsWith(query)) return 1;
  if (name.includes(query)) return 2;
  const path = pastHome(row.path).toLocaleLowerCase();
  if (/[/\\]/.test(query)) return path.includes(query) ? 3 : noMatch;
  const words = [...(row.hint ?? "").toLocaleLowerCase().split(/\s+/), ...path.split(/[/\\]/)];
  return words.some((w) => w.startsWith(query)) ? 3 : noMatch;
}

// pastHome is path with a home directory at its start as "~".
export const pastHome = (path: string) =>
  path.replace(/^(\/Users\/[^/]+|\/home\/[^/]+|\/root|[A-Za-z]:\\Users\\[^\\]+)(?=$|[/\\])/, "~");
