import { AppWindowMacIcon, Folder01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { PathKind } from "@vandra/app";
import {
  createContext,
  type ReactNode,
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuTrigger,
} from "@/components/ui/context-menu";
import { toast } from "@/components/ui/toast";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { MessageMention, MessageMentionLabel } from "@/components/user-message";
import { localPathClick } from "../shared/localPathClick.ts";
import { t } from "../shared/messages.ts";
import { showLocalPath } from "../shared/shell.ts";
import { fileGlyph } from "./fileGlyph.ts";
import { localPathKind } from "./localLinkPath.ts";
import { type NodePathActions, useNodePath } from "./preview.tsx";

// Whether a press on a path link opens it on the Node (preview, download, or
// Finder on the local Mac), given by the workspace and agent reply.
export const LocalPathShowing = createContext(false);

// LocalPathLink is a path on the agent's machine, as a chip with the
// file's icon, so it never passes for a web link; its tooltip names the
// whole path. Where `show` and the workspace can read the Node's files, a
// press opens the file or directory in the preview panel (or downloads it,
// or reveals it in Finder when preferred on the local Mac); otherwise it
// copies the path.
export function LocalPathLink({
  path,
  show,
  children,
}: {
  path: string;
  show: boolean;
  children: ReactNode;
}) {
  const nodePath = useNodePath();
  const localAction = useSyncExternalStore(localPathClick.subscribe, () => localPathClick.action);
  const kind = localPathKind(path);
  const [inspected, setInspected] = useState<{
    path: string;
    nodePath: NodePathActions;
    kind: PathKind;
  } | null>(null);
  const actualKind =
    inspected && inspected.path === path && inspected.nodePath === nodePath ? inspected.kind : null;
  const mounted = useRef(true);
  useEffect(
    () => () => {
      mounted.current = false;
    },
    [],
  );
  const glyph =
    kind === "app"
      ? AppWindowMacIcon
      : kind === "folder"
        ? Folder01Icon
        : fileGlyph(path.slice(path.lastIndexOf("/") + 1), "");
  const interactive = show && nodePath !== undefined;
  const canReveal = interactive && nodePath.canReveal;
  const open = () => {
    if (!nodePath) return;
    void nodePath.open(path);
  };
  const download = () => {
    if (!nodePath) return;
    void nodePath.download(path);
  };
  const reveal = () => {
    showLocalPath(path).catch((e: unknown) =>
      toast.add({
        title: t("session.showPathFailed"),
        description: e instanceof Error ? e.message : String(e),
      }),
    );
  };
  const copy = () => {
    navigator.clipboard.writeText(path).then(
      () => toast.add({ title: t("devices.copied") }),
      () => toast.add({ title: t("devices.copyFailed") }),
    );
  };
  const onPress = !interactive ? copy : canReveal && localAction === "finder" ? reveal : open;
  const chip = (
    <MessageMention className="max-w-full" onClick={onPress}>
      <HugeiconsIcon icon={glyph} strokeWidth={2} aria-hidden />
      <MessageMentionLabel>{children}</MessageMentionLabel>
    </MessageMention>
  );
  const tip = (
    <Tooltip>
      <TooltipTrigger render={chip} />
      <TooltipContent className="break-all">{path}</TooltipContent>
    </Tooltip>
  );
  if (!interactive) return tip;
  const onMenuOpenChange = (isOpen: boolean) => {
    if (!isOpen || !nodePath || actualKind !== null) return;
    const reqPath = path;
    const reqNodePath = nodePath;
    void reqNodePath.inspect(reqPath).then((resolved) => {
      if (mounted.current && resolved !== undefined) {
        setInspected({ path: reqPath, nodePath: reqNodePath, kind: resolved });
      }
    });
  };
  return (
    <ContextMenu onOpenChange={onMenuOpenChange}>
      <ContextMenuTrigger render={<span className="inline-flex max-w-full align-baseline" />}>
        {tip}
      </ContextMenuTrigger>
      <ContextMenuContent>
        <ContextMenuItem onClick={open}>{t("session.openPath")}</ContextMenuItem>
        {actualKind === PathKind.FILE && (
          <ContextMenuItem onClick={download}>{t("session.downloadPath")}</ContextMenuItem>
        )}
        {canReveal && <ContextMenuItem onClick={reveal}>{t("session.showPath")}</ContextMenuItem>}
        <ContextMenuItem onClick={copy}>{t("session.copyPath")}</ContextMenuItem>
      </ContextMenuContent>
    </ContextMenu>
  );
}
