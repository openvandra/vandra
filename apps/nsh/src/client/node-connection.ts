import type { Snapshot } from "./client.ts";

/** How the machine that is open is reached: away only once it had time to answer. */
export function nodeConnection(state: Pick<Snapshot, "connected" | "nodeId" | "topology">) {
  if (state.connected) return "connected";
  const machine = state.topology.find(({ id }) => id === state.nodeId);
  return machine?.connection === "disconnected" ? "disconnected" : "connecting";
}
