import { useEffect, useState } from "react";
import { StatusMark } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import { Item, ItemActions, ItemContent, ItemDescription, ItemTitle } from "@/components/ui/item";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { type ShellAppUpdate, shellApp } from "../shared/shell.ts";
import type { NotesClient } from "./fetchNotes.ts";
import { ReleaseNotes } from "./ReleaseNotes.tsx";

// status words the shell's state and the tone of its mark.
function status(update: ShellAppUpdate | null, masked: boolean) {
  switch (update?.state) {
    case "downloading":
      return { text: t("appUpdate.downloading"), tone: "info" as const, busy: true };
    case "ready":
      return { text: t("appUpdate.installing"), tone: "success" as const, busy: true };
    case "available":
      return { text: t("appUpdate.available"), tone: "info" as const, busy: false };
    case "current":
      return { text: t("appUpdate.current"), tone: "success" as const, busy: false };
    case "error":
      return {
        text: privateText(update.error ?? t("appUpdate.failed"), masked),
        tone: "destructive" as const,
        busy: false,
      };
    default:
      return { text: t("appUpdate.checking"), tone: "neutral" as const, busy: true };
  }
}

// useAppUpdate is the shell's own update, checked once when first used;
// no app where the shell installs none.
export function useAppUpdate() {
  const [app] = useState(shellApp);
  const [update, setUpdate] = useState<ShellAppUpdate | null>(null);
  useEffect(() => {
    if (!app) return;
    const stop = app.watch((next) => {
      setUpdate(next);
    });
    app.check();
    return stop;
  }, [app]);
  return { app, update };
}

// AppUpdate is the app's version, whether a newer one is out, and the way
// to install it, as settings show it and a page that needs a newer app
// offers it; nothing where the shell installs none.
export function AppUpdate() {
  return <AppUpdateItem {...useAppUpdate()} />;
}

// AppUpdateItem is AppUpdate of a state its caller holds.
export function AppUpdateItem({
  app,
  update,
  client,
}: ReturnType<typeof useAppUpdate> & { client?: NotesClient | undefined }) {
  const masked = useMasking();
  if (!app) return null;
  const s = status(update, masked);
  const offered = update?.state === "available";
  const working = update?.state === "downloading" || update?.state === "ready";
  const installed = update?.installed ?? app.installed;
  return (
    <Item variant="outline" size="sm" className="w-full">
      <ItemContent className="min-w-0 cursor-default">
        <ItemTitle>{t("appUpdate.version", { version: installed })}</ItemTitle>
        <ItemDescription className="flex items-center gap-2">
          <StatusMark tone={s.tone} busy={s.busy} label={s.text} />
          <span
            role="status"
            className={`min-w-0 ${s.tone === "destructive" ? "break-words" : "truncate"}`}
          >
            {s.text}
          </span>
        </ItemDescription>
        <ReleaseNotes client={client} version={update?.available || installed} />
      </ItemContent>
      <ItemActions>
        {offered ? (
          <Button size="sm" onClick={() => app.install()}>
            {t("appUpdate.install", { version: update?.available ?? "" })}
          </Button>
        ) : (
          <Button size="sm" variant="outline" disabled={working} onClick={() => app.check()}>
            {t("appUpdate.check")}
          </Button>
        )}
      </ItemActions>
    </Item>
  );
}
