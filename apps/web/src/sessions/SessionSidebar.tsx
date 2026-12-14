import { type ComponentProps, useState } from "react";
import { AgentAppSidebar } from "@/components/agent-app/agent-app-sidebar";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { FoldProvider } from "@/hooks/use-fold";
import { t } from "../shared/messages.ts";
import { readSidebarFolds, saveSidebarFolds } from "./sidebarFolds.ts";

export function SessionSidebar(props: ComponentProps<typeof AgentAppSidebar>) {
  const [choices] = useState(readSidebarFolds);
  const [view, setView] = useState<"parent" | "depends_on">("parent");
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
        {view === "depends_on" ? (
          <p className="p-4 text-sm text-muted-foreground">{t("sidebar.noDependencies")}</p>
        ) : undefined}
      </AgentAppSidebar>
    </FoldProvider>
  );
}
