import { useEffect, useMemo, useRef } from "react";

// steadyOrder is next's ids in the order prev had them, so that rows keep
// their places under the reader as what orders them changes; ids new
// since come first, in next's order.
export function steadyOrder(prev: readonly string[], next: readonly string[]): string[] {
  const now = new Set(next);
  const kept = new Set(prev.filter((id) => now.has(id)));
  return [...next.filter((id) => !kept.has(id)), ...kept];
}

// useSteadyOrder keeps rows in the order they were first shown in until
// reset changes, as when the reader searches or turns to another machine.
export function useSteadyOrder<T>(rows: T[], id: (row: T) => string, reset: string): T[] {
  const last = useRef<{ reset: string; order: string[] } | null>(null);
  const ids = rows.map(id);
  const key = ids.join("\n");
  // biome-ignore lint/correctness/useExhaustiveDependencies: key stands for ids.
  const order = useMemo(
    () => (last.current?.reset === reset ? steadyOrder(last.current.order, ids) : ids),
    [key, reset],
  );
  useEffect(() => {
    last.current = { reset, order };
  }, [reset, order]);
  const byId = new Map(rows.map((row) => [id(row), row]));
  return order.map((i) => byId.get(i)!);
}
