import type { AppProject } from "agentui/native";

export function projectNames(projects: readonly AppProject[]) {
  const names = new Map<string, { name: string; hint?: string }>();
  const groups = new Map<string, { project: AppProject; parents: string[] }[]>();
  for (const project of projects) {
    const parents = project.path.split(/[\\/]+/).filter(Boolean);
    const folder = parents.pop();
    const name = project.name ?? folder ?? project.path;
    const group = groups.get(name) ?? [];
    group.push({ project, parents });
    groups.set(name, group);
  }
  for (const [name, group] of groups) {
    const longest = group.reduce((length, row) => Math.max(length, row.parents.length), 0);
    let hints: string[] = [];
    for (let depth = 1; group.length > 1 && depth <= longest; depth++) {
      hints = group.map(({ parents }) => parents.slice(-depth).join("/"));
      if (new Set(hints).size === group.length) break;
    }
    group.forEach(({ project }, index) => {
      names.set(project.id, { name, hint: project.hint || hints[index] || undefined });
    });
  }
  return names;
}
