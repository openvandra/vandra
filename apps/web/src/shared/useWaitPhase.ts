import { useEffect, useState, useSyncExternalStore } from "react";
import { WaitPhaseController, type WaitStatus } from "./waitPhase.ts";

const preference = "(prefers-reduced-motion: reduce)";
const subscribe = (changed: () => void) => {
  const query = matchMedia(preference);
  query.addEventListener("change", changed);
  return () => query.removeEventListener("change", changed);
};
const snapshot = () => matchMedia(preference).matches;

function useWaitController(status: WaitStatus, delay: number, ready = true) {
  const reduced = useSyncExternalStore(subscribe, snapshot, () => false);
  const [controller] = useState(() => new WaitPhaseController(delay));
  const phase = useSyncExternalStore(
    controller.subscribe,
    controller.snapshot,
    controller.snapshot,
  );
  useEffect(() => {
    controller.update(status, reduced, ready);
  }, [controller, status, reduced, ready]);
  useEffect(() => () => controller.dispose(), [controller]);
  return { controller, phase };
}

export function useWaitPhase(status: WaitStatus, delay = 300) {
  return useWaitController(status, delay).phase;
}

export function useConnectionPhase(status: WaitStatus, ready = true) {
  const { controller, phase } = useWaitController(status, 1000, ready);
  return { phase, contentVisible: controller.contentVisible };
}
