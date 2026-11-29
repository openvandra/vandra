import { type Uri, uriNetworkId, uriNodeId } from "@vandra/app";
import type { Route } from "./route.ts";

// resourceRoute is where a link naming uri opens on a device of network,
// whose Nodes are nodes (each by its roster id, in hex, and its key): a
// conversation for a session, or a thread or message in it; the Node's
// own page for anything else on it. elsewhere where uri is of another
// Network; undefined for a Node this device does not have.
export function resourceRoute(
  uri: Uri,
  network: Uint8Array,
  nodes: { node?: string | undefined; key: string }[],
): Route | "elsewhere" | undefined {
  if (uri.network !== uriNetworkId(network)) return "elsewhere";
  const key = nodes.find((n) => n.node && uriNodeId(n.node) === uri.node)?.key;
  if (!key) return undefined;
  return uri.session
    ? { kind: "conversation", id: uri.session, node: key }
    : { kind: "new", node: key };
}
