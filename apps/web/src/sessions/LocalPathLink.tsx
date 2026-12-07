import { AppWindowMacIcon, Folder01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { createContext, type ReactNode } from "react";
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuTrigger,
} from "@/components/ui/context-menu";
import { toast } from "@/components/ui/toast";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { MessageMention, MessageMentionLabel } from "@/components/user-message";
import { t } from "../shared/messages.ts";
import { showLocalPath } from "../shared/shell.ts";
import { fileGlyph } from "./fileGlyph.ts";
import { localPathKind } from "./localLinkPath.ts";

// Whether a press on a local path shows it in Finder, given by the workspace.
export const LocalPathShowing = createContext(false);

// LocalPathLink is a path on the agent's machine, as a chip with the
// file's icon, so it never passes for a web link; its tooltip names the
// whole path. A press copies the path; where `show`, it shows the path in
// Finder instead, and the chip's context menu offers both.
export function LocalPathLink({
  path,
  show,
  children,
}: {
  path: string;
  show: boolean;
  children: ReactNode;
}) {
  const kind = localPathKind(path);
  const glyph =
    kind === "app"
      ? AppWindowMacIcon
      : kind === "folder"
        ? Folder01Icon
        : fileGlyph(path.slice(path.lastIndexOf("/") + 1), "");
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
  const chip = (
    <MessageMention className="max-w-full" onClick={show ? reveal : copy}>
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
  if (!show) return tip;
  return (
    <ContextMenu>
      <ContextMenuTrigger render={<span className="inline-flex max-w-full align-baseline" />}>
        {tip}
      </ContextMenuTrigger>
      <ContextMenuContent>
        <ContextMenuItem onClick={reveal}>{t("session.showPath")}</ContextMenuItem>
        <ContextMenuItem onClick={copy}>{t("session.copyPath")}</ContextMenuItem>
      </ContextMenuContent>
    </ContextMenu>
  );
}
