import type { Found } from "../shared/shell.ts";

// FoundNetwork is a Network some of whose Nodes were found: joining one of
// them joins it.
export interface FoundNetwork {
  network: string;
  // name is the Network's, or, where its Nodes say none, its first Node's.
  name: string;
  // node is the Node a join knocks on, the first by name.
  node: Found;
  nodes: Found[];
}

// networksOf groups the Nodes found by their Network, in the order of
// their names.
export function networksOf(found: Found[]): FoundNetwork[] {
  const groups = new Map<string, Found[]>();
  for (const f of found) groups.set(f.network, [...(groups.get(f.network) ?? []), f]);
  return [...groups]
    .map(([network, nodes]) => {
      const sorted = [...nodes].sort(
        (a, b) => a.name.localeCompare(b.name) || a.key.localeCompare(b.key),
      );
      const node = sorted[0]!;
      const name = sorted.find((f) => f.networkName)?.networkName ?? node.name;
      return { network, name, node, nodes: sorted };
    })
    .sort((a, b) => a.name.localeCompare(b.name) || a.network.localeCompare(b.network));
}
