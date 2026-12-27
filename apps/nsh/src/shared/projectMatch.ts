// MatchedProject is what matching and ordering a project read of it.
export type MatchedProject = {
  node: { key: string };
  path: string;
  name: string;
  hint?: string | undefined;
  active: number;
};

export type ProjectSort = "recent" | "name";

// visibleProjects is the projects on node, or on every Node for none, that
// text matches, the best matches first, then as sort has them.
export function visibleProjects<R extends MatchedProject>(
  rows: R[],
  text: string,
  node: string,
  sort: ProjectSort,
): R[] {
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
function matchRank(row: MatchedProject, query: string): number {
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
