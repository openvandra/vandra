import type { ReactNode } from "react";

// Facts are one line of facts, apart by middots.
export function Facts({ items }: { items: ReactNode[] }) {
  return (
    <span className="flex flex-wrap items-center gap-x-2 text-muted-foreground text-sm tabular-nums">
      {items.map((item, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: the facts have no ids and keep their order.
        <span key={i} className="flex min-w-0 items-center gap-2">
          {i > 0 && <span aria-hidden>·</span>}
          {item}
        </span>
      ))}
    </span>
  );
}
