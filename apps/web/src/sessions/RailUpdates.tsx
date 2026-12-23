import { Download04Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { type ReactNode, useEffect, useState } from "react";
import {
  AgentAppRailItem,
  AgentAppRailLabel,
  railItem,
} from "@/components/agent-app/agent-app-rail";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import {
  Popover,
  PopoverContent,
  PopoverHeader,
  PopoverTitle,
  PopoverTrigger,
} from "@/components/ui/popover";
import { SidebarMenuButton } from "@/components/ui/sidebar";
import type { NodeClient } from "../node/nodes.ts";
import { t } from "../shared/messages.ts";
import { UpdateWatches } from "./nodeUpdates.tsx";
import { UpdateList, useUpdates } from "./UpdateList.tsx";

// RailUpdates, in the rail, shows only while a Node this client reaches,
// or the app it runs in, has a release to install: a list of them, each
// to update alone or all at once, the Node this client goes through last.
// With dialog, the list is a dialog opened from elsewhere (the iOS app's
// bar's menu), and onWaiting hears how many wait.
export function RailUpdates({
  nodes,
  entryKey,
  bar,
  dialog: shown,
  onWaiting,
}: {
  nodes: NodeClient[];
  entryKey: string;
  bar: boolean;
  dialog?: { open: boolean; onOpenChange: (open: boolean) => void };
  onWaiting?: (count: number) => void;
}) {
  const state = useUpdates(nodes, entryKey);
  const { waiting, dialog, settle } = state;
  useEffect(() => onWaiting?.(waiting), [onWaiting, waiting]);
  // Open, the list stays while what it lists goes, as a Node checking
  // stops offering its release: closed, it is gone.
  const [popover, setPopover] = useState(false);
  const open = shown ? shown.open : popover;
  useEffect(() => {
    if (!open) settle();
  }, [open, settle]);

  const watch = <UpdateWatches nodes={nodes.filter((n) => n.entry.state === "connected")} />;
  // The watches keep their place, first of the same three, whether or not
  // anything is listed, so showing the list does not subscribe them again.
  if (state.pending.length === 0 && !state.appListed && !open)
    return (
      <>
        {watch}
        {null}
        {null}
      </>
    );

  const list: ReactNode = (
    <>
      <UpdateList state={state} pending />
      {waiting > 1 && (
        <Button disabled={state.busy} onClick={() => void state.installAll()}>
          {t("updates.all")}
        </Button>
      )}
      {/* Nodes check hourly: a release out since is found at once here. */}
      <Button
        variant="ghost"
        disabled={state.checking || state.connected.length === 0}
        onClick={() => void state.check(state.connected)}
      >
        {state.checking ? t("update.checking") : t("machine.checkAll")}
      </Button>
    </>
  );
  if (shown)
    return (
      <>
        {watch}
        <Dialog open={shown.open} onOpenChange={shown.onOpenChange}>
          <DialogContent closeLabel={t("markdown.close")}>
            <DialogHeader>
              <DialogTitle>{t("update.title")}</DialogTitle>
            </DialogHeader>
            {list}
          </DialogContent>
        </Dialog>
        {dialog}
      </>
    );

  const icon = <HugeiconsIcon icon={Download04Icon} strokeWidth={2} />;
  const label = t("updates.title");
  return (
    <>
      {watch}
      <Popover open={popover} onOpenChange={setPopover}>
        <PopoverTrigger
          render={
            bar ? (
              <AgentAppRailItem icon={icon} label={label} />
            ) : (
              <SidebarMenuButton aria-label={label} title={label} className={railItem} />
            )
          }
        >
          {bar ? undefined : (
            <>
              {icon}
              <AgentAppRailLabel>{label}</AgentAppRailLabel>
            </>
          )}
        </PopoverTrigger>
        <PopoverContent side={bar ? "top" : "inline-end"} align="end" className="w-80">
          <PopoverHeader>
            <PopoverTitle>{t("update.title")}</PopoverTitle>
          </PopoverHeader>
          {list}
        </PopoverContent>
      </Popover>
      {dialog}
    </>
  );
}
