// machineHints tells apart projects of one name on different machines by
// the machine's name: the directories above them would mostly show the
// user's home on each ("ada/src", "lin/src"). Where two of one
// name are on the same machine, their directories tell them apart instead.
export function machineHints(
  projects: { id: string; path: string; node: { key: string; name: string } }[],
): Map<string, string> {
  const byName = new Map<string, typeof projects>();
  for (const project of projects) {
    const name = folderName(project.path);
    byName.set(name, [...(byName.get(name) ?? []), project]);
  }
  const hints = new Map<string, string>();
  for (const same of byName.values()) {
    if (same.length < 2) continue;
    const machines = new Set(same.map((project) => project.node.key));
    if (machines.size !== same.length) continue;
    for (const project of same) hints.set(project.id, project.node.name);
  }
  return hints;
}

// folderName is a project's name: its directory's.
export const folderName = (path: string) =>
  path
    .split(/[\\/]+/)
    .filter(Boolean)
    .at(-1) ?? path;
