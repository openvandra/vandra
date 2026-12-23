// machineHints gives every project on another machine its machine's name, and
// tells apart projects of one name on different machines by the machine's name:
// the directories above them would mostly show the user's home on each
// ("ada/src", "lin/src"). Where two of one name are on the same machine, their
// directories tell them apart instead (with the machine's name too when remote).
export function machineHints(
  projects: { id: string; path: string; node: { key: string; name: string } }[],
  here?: string,
): Map<string, string> {
  const byName = new Map<string, typeof projects>();
  for (const project of projects) {
    const name = folderName(project.path);
    byName.set(name, [...(byName.get(name) ?? []), project]);
  }
  const hints = new Map<string, string>();
  for (const same of byName.values()) {
    const machines = new Set(same.map((project) => project.node.key));
    if (same.length >= 2 && machines.size === same.length) {
      for (const project of same) hints.set(project.id, project.node.name);
      continue;
    }
    if (here === undefined) continue;
    const dirs = same.length >= 2 ? dirHints(same) : undefined;
    for (const project of same) {
      if (project.node.key === here || !project.node.name) continue;
      const dir = dirs?.get(project.id);
      hints.set(project.id, dir ? `${dir} · ${project.node.name}` : project.node.name);
    }
  }
  return hints;
}

const segments = (path: string) => path.split(/[\\/]+/).filter(Boolean);

function dirHints(same: { id: string; path: string }[]): Map<string, string> {
  const parents = same.map((project) => segments(project.path).slice(0, -1));
  const longest = Math.max(...parents.map((parts) => parts.length));
  const hints = new Map<string, string>();
  for (let depth = 1; depth <= longest; depth++) {
    const labels = parents.map((parts) => parts.slice(-depth).join("/"));
    if (new Set(labels).size === labels.length || depth === longest) {
      same.forEach((project, index) => {
        if (labels[index]) hints.set(project.id, labels[index]);
      });
      break;
    }
  }
  return hints;
}

// folderName is a project's name: its directory's.
export const folderName = (path: string) => segments(path).at(-1) ?? path;
