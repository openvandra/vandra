import { Download04Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { decodeUpdate, UPDATE, type Update, UpdateState } from "@vandra/app";
import { type ReactNode, useEffect, useSyncExternalStore } from "react";
import { AgentAppRailItem, railItem } from "@/components/agent-app/agent-app-rail";
import { StatusMark } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemTitle,
} from "@/components/ui/item";
import {
  Popover,
  PopoverContent,
  PopoverHeader,
  PopoverTitle,
  PopoverTrigger,
} from "@/components/ui/popover";
import { SidebarMenuButton } from "@/components/ui/sidebar";
import { useCollection } from "../node/hooks.ts";
import type { NodeClient } from "../node/nodes.ts";
import { t } from "../shared/messages.ts";
import { useAppUpdate } from "./AppUpdateSettings.tsx";
import { relative } from "./PastSessions.tsx";
import { updateOffered, updateStatus } from "./update.ts";
import { useUpdateInstall } from "./useUpdateInstall.tsx";

// installing says a Node is on its way to a release it was asked for.
const installing = (u: Update) =>
  u.state === UpdateState.DOWNLOADING || u.state === UpdateState.READY;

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
  const updates = useSyncExternalStore(known.subscribe, known.get);
  const { app, update: appUpdate } = useAppUpdate();
  const { install, errors, busy, dialog } = useUpdateInstall(entryKey);
  const connected = nodes.filter((n) => n.entry.state === "connected");
  const listed = connected.filter((n) => {
    const u = updates[n.entry.key];
    return u && (updateOffered(u) || installing(u));
  });
  const offered = listed.filter((n) => updateOffered(updates[n.entry.key]));
  const appOffered = appUpdate?.state === "available";
  const appListed =
    appOffered || appUpdate?.state === "downloading" || appUpdate?.state === "ready";

  const installAll = async () => {
    await install(offered);
    // The app last: its installer takes the screen.
    if (appOffered) app?.install();
  };

  const waiting = offered.length + (appOffered ? 1 : 0);
  useEffect(() => onWaiting?.(waiting), [onWaiting, waiting]);

  const watch = connected.map((n) => <UpdateWatch key={n.entry.key} node={n} />);
  // The watches keep their place, first of the same three, whether or not
  // anything is listed, so showing the list does not subscribe them again.
  if (listed.length === 0 && !appListed)
    return (
      <>
        {watch}
        {null}
        {null}
      </>
    );

  const list: ReactNode = (
    <>
      <ItemGroup>
        {app && appListed && (
          <Item size="sm">
            <ItemContent className="min-w-0">
              <ItemTitle>{t("updates.thisApp")}</ItemTitle>
              <ItemDescription>
                {t("updates.from", {
                  from: appUpdate?.installed ?? app.installed,
                  to: appUpdate?.available ?? "",
                })}
              </ItemDescription>
            </ItemContent>
            <ItemActions>
              <Button size="sm" disabled={!appOffered} onClick={() => app.install()}>
                {t("updates.one")}
              </Button>
            </ItemActions>
          </Item>
        )}
        {listed.map((n) => {
          const u = updates[n.entry.key]!;
          const status = installing(u) ? updateStatus(u, (ms) => relative(ms)) : undefined;
          const error = errors[n.entry.key];
          return (
            <Item key={n.entry.key} size="sm">
              <ItemContent className="min-w-0">
                <ItemTitle>{n.entry.name}</ItemTitle>
                <ItemDescription className="flex items-center gap-2">
                  {status && (
                    <StatusMark tone={status.tone} busy={status.busy} label={status.text} />
                  )}
                  <span role="status" className="min-w-0 truncate">
                    {error ??
                      status?.text ??
                      t("updates.from", { from: u.version, to: u.available })}
                  </span>
                </ItemDescription>
              </ItemContent>
              <ItemActions>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={busy || !updateOffered(u)}
                  onClick={() => void install([n])}
                >
                  {t("updates.one")}
                </Button>
              </ItemActions>
            </Item>
          );
        })}
      </ItemGroup>
      {waiting > 1 && (
        <Button disabled={busy} onClick={() => void installAll()}>
          {t("updates.all")}
        </Button>
      )}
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
      <Popover>
        <PopoverTrigger
          render={
            bar ? (
              <AgentAppRailItem icon={icon} label={label} />
            ) : (
              <SidebarMenuButton aria-label={label} title={label} className={railItem} />
            )
          }
        >
          {bar ? undefined : icon}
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

// known is what each Node last told of its update, by key, outside any
// component: the rail may be built again, and starting from nothing would
// hide the list until every Node tells again.
const known = (() => {
  let all: Record<string, Update> = {};
  const listeners = new Set<() => void>();
  return {
    get: () => all,
    set: (key: string, update: Update) => {
      all = { ...all, [key]: update };
      for (const l of listeners) l();
    },
    subscribe: (l: () => void) => {
      listeners.add(l);
      return () => listeners.delete(l);
    },
  };
})();

// UpdateWatch mirrors one Node's update into known.
function UpdateWatch({ node }: { node: NodeClient }) {
  const rows = useCollection(node.client, UPDATE);
  const data = rows?.find((r) => r.id === UPDATE)?.data;
  const key = node.entry.key;
  useEffect(() => {
    if (data) known.set(key, decodeUpdate(data));
  }, [key, data]);
  return null;
}
