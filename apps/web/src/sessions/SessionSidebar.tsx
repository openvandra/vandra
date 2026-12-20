import { type ComponentProps, useState } from "react";
import { AgentAppSidebar } from "@/components/agent-app/agent-app-sidebar";
import { FoldProvider } from "@/hooks/use-fold";
import { readSidebarFolds, saveSidebarFolds } from "./sidebarFolds.ts";

export function SessionSidebar(props: ComponentProps<typeof AgentAppSidebar>) {
  const [choices] = useState(readSidebarFolds);
  return (
    <FoldProvider defaultValue={choices} onValueChange={saveSidebarFolds}>
      <AgentAppSidebar {...props} />
    </FoldProvider>
  );
}
