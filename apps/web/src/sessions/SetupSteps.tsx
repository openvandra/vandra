import type { ReactNode } from "react";

// SetupSteps walks through setting something up, one numbered step after
// another; each says what to do, with what it needs under it.
export function SetupSteps({ children }: { children: ReactNode }) {
  return <ol className="grid gap-4">{children}</ol>;
}

export function SetupStep({
  n,
  title,
  children,
}: {
  n: number;
  title: ReactNode;
  children?: ReactNode;
}) {
  return (
    <li className="grid grid-cols-[auto_minmax(0,1fr)] gap-3">
      <span
        aria-hidden
        className="flex size-5 items-center justify-center rounded-full border text-muted-foreground text-xs tabular-nums"
      >
        {n}
      </span>
      <div className="grid min-w-0 gap-2">
        <p className="text-sm">{title}</p>
        {children}
      </div>
    </li>
  );
}
