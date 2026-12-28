import type { Snapshot } from "./client.ts";

type Catalog = Pick<
  Snapshot,
  "machines" | "nodeResourceId" | "nodeId" | "nodeName" | "sidebarNodes"
>;

export function pluginMachines(state: Catalog) {
  const options = state.machines.flatMap((machine) => {
    const id =
      machine.node === state.nodeResourceId
        ? state.nodeId
        : state.sidebarNodes.find((node) => node.resource === machine.node)?.key;
    return id ? [{ id, name: machine.name || id, offline: machine.offline }] : [];
  });
  if (state.nodeId && !options.some((item) => item.id === state.nodeId)) {
    options.unshift({ id: state.nodeId, name: state.nodeName || state.nodeId, offline: undefined });
  }
  return options.map((item) => {
    const peers = options.filter((other) => other.name === item.name && other.id !== item.id);
    if (!peers.length) return item;
    let length = 8;
    while (
      length < item.id.length &&
      peers.some((peer) => peer.id.startsWith(item.id.slice(0, length)))
    )
      length++;
    return { ...item, name: `${item.id.slice(0, length)} · ${item.name}` };
  });
}

export function pluginSessions(
  state: Pick<Snapshot, "nodeId" | "sessionsReady" | "sessions" | "sidebarNodes">,
  id: string,
) {
  const node = id === state.nodeId ? state : state.sidebarNodes.find((peer) => peer.key === id);
  return node?.sessionsReady ? node.sessions : undefined;
}
