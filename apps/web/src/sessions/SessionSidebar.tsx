import { type ComponentProps, useState } from "react";
import { AgentAppSidebar } from "@/components/agent-app/agent-app-sidebar";
import {
  SidebarGroup,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { FoldProvider } from "@/hooks/use-fold";
import { t } from "../shared/messages.ts";
import type { Dependencies, SessionEdge } from "./sessionEdges.ts";
import { readSidebarFolds, saveSidebarFolds } from "./sidebarFolds.ts";

export function SessionSidebar({
  dependencies,
  ...props
}: ComponentProps<typeof AgentAppSidebar> & { dependencies: Dependencies }) {
  const [choices] = useState(readSidebarFolds);
  const [view, setView] = useState<SessionEdge["type"]>("parent");
  return (
    <FoldProvider defaultValue={choices} onValueChange={saveSidebarFolds}>
      <AgentAppSidebar
        {...props}
        viewSelector={
          <Tabs
            value={view}
            onValueChange={(value) => {
              if (value === "parent" || value === "depends_on") setView(value);
            }}
          >
            <TabsList aria-label={t("sidebar.view")} className="w-full">
              <TabsTrigger value="parent" className="touch-target">
                {t("sidebar.tree")}
              </TabsTrigger>
              <TabsTrigger value="depends_on" className="touch-target">
                {t("sidebar.dependencies")}
              </TabsTrigger>
            </TabsList>
          </Tabs>
        }
      >
        {view === "parent" ? undefined : dependencies.size ? (
          [...dependencies].map(([source, targets]) => (
            <SidebarGroup key={source.id}>
              <SidebarGroupLabel render={<a href={props.href?.({ conversation: source.id })} />}>
                <span className="truncate">{source.title}</span>
              </SidebarGroupLabel>
              <SidebarMenu>
                {[...targets].map((target) => (
                  <SidebarMenuItem key={target.id}>
                    <SidebarMenuButton
                      render={<a href={props.href?.({ conversation: target.id })} />}
                      isActive={props.current?.conversation === target.id}
                    >
                      {target.icon}
                      <span>{target.title}</span>
                    </SidebarMenuButton>
                  </SidebarMenuItem>
                ))}
              </SidebarMenu>
            </SidebarGroup>
          ))
        ) : (
          <p className="p-4 text-sm text-muted-foreground">{t("sidebar.noDependencies")}</p>
        )}
      </AgentAppSidebar>
    </FoldProvider>
  );
}
