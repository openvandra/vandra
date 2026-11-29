// projectOf names the project dir is in: the deepest of projects holding
// it; "" in none.
export function projectOf(dir: string, projects: readonly { path: string }[]): string {
  const within = projects
    .filter((p) => dir === p.path || dir.startsWith(`${p.path}/`) || dir.startsWith(`${p.path}\\`))
    .sort((a, b) => b.path.length - a.path.length)[0];
  return within ? baseName(within.path.replace(/[\\/]+$/, "")) : "";
}

const baseName = (path: string) => path.split(/[\\/]/).at(-1) || path;
