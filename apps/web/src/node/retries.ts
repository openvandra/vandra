import type { RemoteState } from "@openvandra/keywire/state";

// What a running turn says of its link to the Node: reconnecting, on
// which try, or offline once the client no longer tries.
export type LinkLoss = { attempt: number } | "offline";

// linkLoss is how a client stands for a running turn: nothing while it
// is connected or first connecting, else the try under way or offline.
export function linkLoss(
  state: RemoteState | "connecting" | "disconnected" | "ended",
  retries: number,
): LinkLoss | undefined {
  if (state === "closed" || state === "ended") return "offline";
  if (state === "connected" || retries === 0) return undefined;
  return { attempt: retries };
}
