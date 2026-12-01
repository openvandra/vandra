import type { ReactNode } from "react";
import { cn } from "@/lib/utils";
import { useMessages } from "./useMessages.ts";

// Pending holds the place of what is still coming. Its skeleton is seen
// only past a short wait, so a quick answer never flashes it.
export function Pending({
  children,
  label,
  className,
}: {
  children: ReactNode;
  label?: string;
  className?: string;
}) {
  const t = useMessages();
  return (
    <div
      role="status"
      aria-label={label ?? t("app.loading")}
      className={cn("animate-wait-in", className)}
    >
      {children}
    </div>
  );
}
