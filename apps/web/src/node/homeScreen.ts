import { shellPairing } from "../shared/shell.ts";
import type { Invite } from "./invite.ts";

// On iOS a page added to the Home Screen keeps its own storage, apart from
// the browser's: a device paired in the browser is not paired there. An
// invite, good once, is kept in the address for the Home Screen app to
// pair with instead. A handoff is for the browser it was opened in.
export function keepForHomeScreen(os: string, homeScreen: boolean, invite: Invite): boolean {
  return os === "ios" && !homeScreen && !invite.handoff;
}

// inHomeScreen says whether the page keeps its own storage, as on the
// Home Screen: there, or in the iOS app, whose page is its own.
export function inHomeScreen(): boolean {
  return (
    shellPairing() !== undefined ||
    (navigator as { standalone?: boolean }).standalone === true ||
    (typeof matchMedia === "function" && matchMedia("(display-mode: standalone)").matches)
  );
}

// keepAddress drops the manifest, so that a page added to the Home Screen
// opens at this address, with its invite, rather than at the manifest's.
export function keepAddress(): void {
  document.querySelector('link[rel="manifest"]')?.remove();
}
