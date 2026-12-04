import { useSyncExternalStore } from "react";
import { type BarAction, type BarEdge, type BarState, parseBarMessage } from "./barMessage.ts";
import { reportBar, shellBarMessages } from "./shell.ts";

// On a phone that has one (the iPhone Duo), the iOS app shows the
// workspace's buttons in the system's vertical bar at the screen's edge:
// the app's areas, the side panel's button, back and forward, and a menu
// of the rest. It says where that bar is, and which button was tapped;
// the page says what the buttons show.

let edge: BarEdge | null = null;
const edgeListeners = new Set<() => void>();
const actionListeners = new Set<(action: BarAction) => void>();

// Heard for as long as the page lives: the app says where the bar is as
// the page loads and as the phone folds.
shellBarMessages((data) => {
  const message = parseBarMessage(data);
  if (!message) return;
  if ("edge" in message) {
    if (message.edge === edge) return;
    edge = message.edge;
    for (const l of edgeListeners) l();
  } else {
    for (const l of actionListeners) l(message.action);
  }
});

/** useBarEdge is the side the app's vertical bar is on; null with none. */
export function useBarEdge(): BarEdge | null {
  return useSyncExternalStore(
    (changed) => {
      edgeListeners.add(changed);
      return () => edgeListeners.delete(changed);
    },
    () => edge,
    () => null,
  );
}

/** onBarAction calls act on each tap on the bar until the returned stop. */
export function onBarAction(act: (action: BarAction) => void): () => void {
  actionListeners.add(act);
  return () => actionListeners.delete(act);
}

/** showBar tells the app what the bar's buttons show. */
export function showBar(state: BarState) {
  reportBar(JSON.stringify(state));
}
