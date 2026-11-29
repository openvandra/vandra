import { invitePeer } from "../node/invite.ts";
import type { Found } from "../shared/shell.ts";

// peerName is what to call the Node an invite link points at: its name, if
// it was found on the local network, or else the host it is at.
export function peerName(link: string, found: Found[]): string {
  const peer = invitePeer(link);
  return found.find((f) => f.key === peer?.key)?.name ?? peer?.host ?? "";
}
