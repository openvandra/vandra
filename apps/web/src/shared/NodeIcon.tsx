import { HugeiconsIcon } from "@hugeicons/react";
import { nodeIcon } from "./nodeIcon.ts";
import { TuxLogo } from "./TuxLogo.tsx";

// NodeIcon marks a Node or device with its operating system's logo, or with
// fallback if the system is unknown.
export function NodeIcon({
  os,
  fallback,
  className,
}: {
  os?: string | undefined;
  fallback?: Parameters<typeof nodeIcon>[1];
  className?: string;
}) {
  const icon = nodeIcon(os, fallback);
  if (icon === "tux") return <TuxLogo className={className} />;
  return <HugeiconsIcon icon={icon} strokeWidth={2} className={className} />;
}
