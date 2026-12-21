import { RefreshIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { UpdateState } from "@vandra/app";
import { useCallback, useState } from "react";
import { StatusMark } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemTitle,
} from "@/components/ui/item";
import type { NodeClient } from "../node/nodes.ts";
import { Masked, useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { AppUpdateItem, useAppUpdate } from "./AppUpdateSettings.tsx";
import { bulkCheck } from "./bulkCheck.ts";
import { useNodeUpdates } from "./nodeUpdates.tsx";
import { relative } from "./PastSessions.tsx";
import { ReleaseNotes } from "./ReleaseNotes.tsx";
import {
  installationUnconfirmed,
  installing,
  statusShown,
  updateFailure,
  updateOffered,
  updateRefused,
  updateStatus,
} from "./update.ts";
import { useUpdateInstall } from "./useUpdateInstall.tsx";

// useUpdates is where the Nodes this client reaches, and the app it runs
// in, are with their releases, and the way to install them: one alone or
// all at once, the Node this client goes through last.
export function useUpdates(nodes: NodeClient[], entryKey: string) {
  const updates = useNodeUpdates();
  const appState = useAppUpdate();
  const installer = useUpdateInstall(entryKey);
  const [checkErrors, setCheckErrors] = useState<Record<string, string>>({});
  const [checking, setChecking] = useState(false);
  // checked are the Nodes asked to check here last, listed with the rest
  // pending until settle, whatever they found.
  const [checked, setChecked] = useState<ReadonlySet<string>>(new Set());
  const connected = nodes.filter((n) => n.entry.state === "connected");
  // One that failed to start on a Node is tried again there alone.
  const offered = connected.filter((n) => {
    const u = updates[n.entry.key];
    return updateOffered(u) && !updateRefused(u);
  });
  const pending = nodes.filter((n) => {
    if (n.entry.state !== "connected") return true;
    const u = updates[n.entry.key];
    if (!u) return true;
    return updateOffered(u) || installing(u) || checked.has(n.entry.key);
  });
  const appUpdate = appState.update;
  const appOffered = appUpdate?.state === "available";
  const installAll = async () => {
    await installer.install(offered);
    // The app last: its installer takes the screen.
    if (appOffered) appState.app?.install();
  };
  // check has targets look for a release now, keeping why each failed.
  const check = async (targets: NodeClient[]) => {
    setChecking(true);
    setChecked(new Set(targets.map((n) => n.entry.key)));
    installer.forget(targets);
    setCheckErrors((all) => {
      const next = { ...all };
      for (const n of targets) delete next[n.entry.key];
      return next;
    });
    try {
      await bulkCheck(targets, (key, answer) => {
        if ("error" in answer) setCheckErrors((all) => ({ ...all, [key]: answer.error }));
      });
    } finally {
      setChecking(false);
    }
  };
  // settle stops listing what the last check found, once it is seen.
  const settle = useCallback(() => {
    setChecked((keys) => (keys.size ? new Set() : keys));
    setCheckErrors((all) => (Object.keys(all).length ? {} : all));
  }, []);
  const uncertain = Object.fromEntries(
    Object.entries(installer.uncertain).filter(([key]) => installationUnconfirmed(updates[key])),
  );
  return {
    ...installer,
    ...appState,
    client: connected[0]?.client,
    updates,
    connected,
    nodes,
    offered,
    pending,
    checked,
    settle,
    waiting: offered.length + (appOffered ? 1 : 0),
    installAll,
    check,
    checking,
    errors: { ...uncertain, ...checkErrors, ...installer.errors },
  };
}

export type Updates = ReturnType<typeof useUpdates>;

// The rail keeps offline and unsynced machines visible alongside pending
// releases and manual check results. Settings lists every machine.
export function UpdateList({ state, pending }: { state: Updates; pending?: boolean }) {
  const { app, update: appUpdate, updates, errors, busy, install } = state;
  const masked = useMasking();
  const listed = pending ? state.pending : state.nodes;
  return (
    <ItemGroup>
      {pending && <AppUpdateItem client={state.client} app={app} update={appUpdate} />}
      {listed.map((n) => {
        const u = updates[n.entry.key];
        const offline = n.entry.state !== "connected";
        if (offline || !u)
          return (
            <Item key={n.entry.key} size="sm" variant={pending ? "default" : "outline"}>
              <ItemContent>
                <ItemTitle>
                  <Masked value={n.entry.name} />
                </ItemTitle>
                <ItemDescription role="status">
                  {offline
                    ? t("update.offline")
                    : privateText(errors[n.entry.key] ?? t("update.unchecked"), masked)}
                </ItemDescription>
              </ItemContent>
            </Item>
          );
        const status = statusShown(u, !!pending, state.checked.has(n.entry.key))
          ? updateStatus(u, (ms) => relative(ms))
          : undefined;
        const error = errors[n.entry.key];
        const offered = updateOffered(u);
        const retry = updateRefused(u);
        const working = u.state === UpdateState.CHECKING || installing(u);
        return (
          <Item key={n.entry.key} size="sm" variant={pending ? "default" : "outline"}>
            <ItemContent className="min-w-0 cursor-default">
              <ItemTitle>
                <Masked value={n.entry.name} />
              </ItemTitle>
              {!pending && (
                <ItemDescription className="tabular-nums">
                  {t("machine.vandra", { version: u.version })}
                </ItemDescription>
              )}
              <ItemDescription className="flex items-center gap-2">
                {status && (
                  <StatusMark
                    tone={error ? "destructive" : status.tone}
                    busy={!error && status.busy}
                    label={privateText(error ?? status.text, masked)}
                  />
                )}
                <span
                  role="status"
                  className={`min-w-0 ${pending && !error && !updateFailure(u) ? "truncate" : "break-words"}`}
                >
                  {privateText(
                    error ??
                      status?.text ??
                      t("updates.from", { from: u.version, to: u.available }),
                    masked,
                  )}
                </span>
              </ItemDescription>
              <ReleaseNotes client={n.client} version={u.available || u.version} />
            </ItemContent>
            <ItemActions>
              {!pending && !offered && (
                <Button
                  variant="ghost"
                  size="icon-sm"
                  className="relative touch-target text-muted-foreground"
                  aria-label={t("machine.check")}
                  title={t("machine.check")}
                  disabled={working}
                  onClick={() => void state.check([n])}
                >
                  <HugeiconsIcon icon={RefreshIcon} strokeWidth={2} />
                </Button>
              )}
              {(offered || (pending && installing(u))) && (
                <Button
                  size="sm"
                  variant="outline"
                  disabled={busy || !offered}
                  onClick={() => void install([n], false, retry ? u?.availableSha256 : "")}
                >
                  {t(retry ? "update.retry" : "updates.one")}
                </Button>
              )}
            </ItemActions>
          </Item>
        );
      })}
    </ItemGroup>
  );
}
