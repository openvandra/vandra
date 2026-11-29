import type { ReactNode } from "react";
import { useAgentAppLayout } from "@/components/agent-app/agent-app";
import { AgentAppRailItem } from "@/components/agent-app/agent-app-rail";
import { useSidebar } from "@/components/ui/sidebar";
import { type Route, routeHref } from "./route.ts";

// PageLink opens one of the Node's pages from the app's rail. Beside the
// sidebar, the current area's link shows or hides it, and another's opens
// its area with the sidebar shown.
export function PageLink({
  to,
  current,
  icon,
  children,
}: {
  to: Route;
  current: boolean;
  icon: ReactNode;
  children: string;
}) {
  const { open, setOpen, setOpenMobile } = useSidebar();
  const layout = useAgentAppLayout();
  const beside = !layout.phone && !layout.railInSidebar;
  return (
    <AgentAppRailItem
      icon={icon}
      label={children}
      href={routeHref(to)}
      current={current}
      onClick={(event) => {
        setOpenMobile(false);
        if (!beside) return;
        if (current) {
          event.preventDefault();
          setOpen(!open);
        } else if (!open) {
          setOpen(true);
        }
      }}
    />
  );
}
