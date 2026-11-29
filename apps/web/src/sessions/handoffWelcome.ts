import { useSyncExternalStore } from "react";

// A device just let in by a handoff is welcomed once, in the session it
// landed in: the sheet that offers to keep it.
let pending = false;
const listeners = new Set<() => void>();

export function welcomeHandoff() {
  pending = true;
  for (const l of listeners) l();
}

export function dismissHandoffWelcome() {
  pending = false;
  for (const l of listeners) l();
}

export function useHandoffWelcome(): boolean {
  return useSyncExternalStore(
    (l) => {
      listeners.add(l);
      return () => listeners.delete(l);
    },
    () => pending,
  );
}
