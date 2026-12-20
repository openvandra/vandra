import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { Button } from "@/components/ui/button";
import { ItemGroup } from "@/components/ui/item";
import type { NodeClient } from "../node/nodes.ts";
import { t } from "../shared/messages.ts";
import { AppUpdateItem } from "./AppUpdateSettings.tsx";
import { UpdateWatches } from "./nodeUpdates.tsx";
import { UpdateList, useUpdates } from "./UpdateList.tsx";

// UpdatesSettings is where this client's app and every Node it reaches
// are with their releases: each to check or install alone, or all at once.
export function UpdatesSettings({ nodes, entryKey }: { nodes: NodeClient[]; entryKey: string }) {
  const state = useUpdates(nodes, entryKey);
  const { app, update, waiting, busy, checking, connected } = state;
  return (
    <>
      <UpdateWatches nodes={nodes.filter((n) => n.entry.state === "connected")} />
      {app && (
        <AgentAppProjectSection title={t("settings.device")}>
          <ItemGroup>
            <AppUpdateItem client={state.client} app={app} update={update} />
          </ItemGroup>
        </AgentAppProjectSection>
      )}
      <AgentAppProjectSection
        title={t("settings.machines")}
        action={
          <span className="flex items-center gap-2">
            <Button
              size="sm"
              variant="ghost"
              disabled={checking || connected.length === 0}
              onClick={() => void state.check(connected)}
            >
              {checking ? t("update.checking") : t("machine.checkAll")}
            </Button>
            {waiting > 1 && (
              <Button size="sm" disabled={busy} onClick={() => void state.installAll()}>
                {t("updates.all")}
              </Button>
            )}
          </span>
        }
      >
        <UpdateList state={state} />
      </AgentAppProjectSection>
      {state.dialog}
    </>
  );
}
