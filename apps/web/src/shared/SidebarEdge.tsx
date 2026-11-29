import { useEffect } from "react";
import { useIsMobile } from "@/hooks/use-mobile";
import { sidebarAtEdge } from "./theme.ts";

// SidebarEdge marks a layout whose sidebar runs to the window's top edge; on
// a phone the sidebar is a sheet and the page meets the edge.
export function SidebarEdge() {
  const phone = useIsMobile();
  useEffect(() => (phone ? undefined : sidebarAtEdge()), [phone]);
  return null;
}
