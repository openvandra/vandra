import { useSyncExternalStore } from "react";

// BackForward is whether the page can go back or forward in its own
// history, as the window's titlebar shows it. Without the Navigation API
// both stay off.
export interface BackForward {
  back: boolean;
  forward: boolean;
}

const none: BackForward = { back: false, forward: false };
let last = none;

function snapshot(): BackForward {
  const nav = globalThis.navigation;
  if (!nav) return none;
  if (last.back !== nav.canGoBack || last.forward !== nav.canGoForward)
    last = { back: nav.canGoBack, forward: nav.canGoForward };
  return last;
}

function subscribe(changed: () => void): () => void {
  const nav = globalThis.navigation;
  if (!nav) return () => {};
  nav.addEventListener("currententrychange", changed);
  return () => nav.removeEventListener("currententrychange", changed);
}

export function useBackForward(): BackForward {
  return useSyncExternalStore(subscribe, snapshot);
}
