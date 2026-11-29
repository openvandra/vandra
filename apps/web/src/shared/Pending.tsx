import type { ReactNode } from "react";
import { cn } from "@/lib/utils";
import { t } from "./messages.ts";

// Pending holds the place of what is still coming. Its skeleton is seen
// only past a short wait, so a quick answer never flashes it.
export function Pending({
  children,
  label = t("app.loading"),
  className,
}: {
  children: ReactNode;
  label?: string;
  className?: string;
}) {
  return (
    <div role="status" aria-label={label} className={cn("animate-wait-in", className)}>
      {children}
    </div>
  );
}
