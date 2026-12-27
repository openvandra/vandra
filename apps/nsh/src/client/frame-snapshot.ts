// Mirrors every authoritative snapshot immediately, but paints only the newest
// one per frame. A burst of log/mirror events must not rebuild the UI per event.
export function frameSnapshot<T>(
  publish: (value: T) => void,
  schedule: (callback: () => void) => number = requestAnimationFrame,
  cancel: (id: number) => void = cancelAnimationFrame,
) {
  let pending: number | undefined;
  let latest: T;
  let closed = false;
  return {
    update(value: T) {
      if (closed) return;
      latest = value;
      if (pending !== undefined) return;
      pending = schedule(() => {
        pending = undefined;
        if (!closed) publish(latest);
      });
    },
    close() {
      closed = true;
      if (pending !== undefined) cancel(pending);
      pending = undefined;
    },
  };
}
