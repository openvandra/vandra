import { twinLink } from "@vandra/app";
import { useEffect } from "react";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { readLink } from "../node/invite.ts";
import { t } from "../shared/messages.ts";
import { computer, firstLaunch } from "../shared/shell.ts";
import { resourceRoute } from "./resourceRoute.ts";
import { navigate, routeHref } from "./route.ts";

// OpenLink follows a vandra:// link opened on a paired device: one of a
// kind a newer Vandra knows offers the update; an invite opened in the
// macOS or Windows app, whose Node is already in a Network, offers to have
// this machine join the invite's instead, or a browser pair with it.
// A link to a resource of this device's Network opens it; of another,
// says so. Anything else goes home.
export function OpenLink({
  link,
  network,
  nodes,
}: {
  link: string;
  network: Uint8Array;
  nodes: { node?: string | undefined; key: string }[];
}) {
  const read = readLink(link);
  const app = firstLaunch.available();
  const target = read && "uri" in read ? resourceRoute(read.uri, network, nodes) : undefined;
  const elsewhere = target === "elsewhere";
  const shown = read?.kind === "unsupported" || (read?.kind === "invite" && app) || elsewhere;
  const to = target && target !== "elsewhere" ? routeHref(target) : undefined;
  useEffect(() => {
    if (shown) return;
    if (to) {
      history.replaceState(null, "", to);
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    } else navigate({ kind: "home" }, true);
  }, [shown, to]);
  const close = (open: boolean) => {
    if (!open) navigate({ kind: "home" }, true);
  };
  if (elsewhere)
    return (
      <AlertDialog open onOpenChange={close}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("link.elsewhere")}</AlertDialogTitle>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogAction onClick={() => close(false)}>{t("dialog.ok")}</AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    );
  if (read?.kind === "unsupported")
    return (
      <AlertDialog open onOpenChange={close}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("link.newer")}</AlertDialogTitle>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("dialog.cancel")}</AlertDialogCancel>
            <AlertDialogAction onClick={() => navigate({ kind: "settings" }, true)}>
              {t("link.update")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    );
  if (read?.kind !== "invite" || !app) return null;
  const { at } = read.invite;
  return (
    <AlertDialog open onOpenChange={close}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t("link.joinTitle")}</AlertDialogTitle>
          <AlertDialogDescription>
            {t("link.joinDrop", { computer: computer() })}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          {at && (
            <Button
              variant="ghost"
              render={<a href={twinLink(at, link)} target="_blank" rel="noopener noreferrer" />}
            >
              {t("link.browser")}
            </Button>
          )}
          <AlertDialogCancel>{t("dialog.cancel")}</AlertDialogCancel>
          <AlertDialogAction variant="destructive" onClick={() => void firstLaunch.rejoin(link)}>
            {t("link.join")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
