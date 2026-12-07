import { useDroppable } from "@dnd-kit/core";
import type { ReactNode } from "react";
import { TabsTrigger } from "@/components/ui/tabs";

const tabDrop = (agent: string) => `tab:${agent}`;

// tabOf is the agent whose tab id is, if it is one.
export const tabOf = (id: unknown): string | undefined =>
  typeof id === "string" && id.startsWith("tab:") ? id.slice("tab:".length) : undefined;

// QuotaTabTrigger is an agent's tab; a session held over it opens it,
// to be dropped on that agent's sources.
export function QuotaTabTrigger({
  agent,
  accepts,
  children,
}: {
  agent: string;
  // accepts is whether the session being dragged may move to its sources.
  accepts: boolean;
  children: ReactNode;
}) {
  const { setNodeRef } = useDroppable({ id: tabDrop(agent), disabled: !accepts });
  return (
    <TabsTrigger ref={setNodeRef} value={agent}>
      {children}
    </TabsTrigger>
  );
}
