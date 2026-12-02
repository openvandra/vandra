import { AppWindowMacIcon, Folder01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { ReactNode } from "react";
import { CopyButton } from "@/components/copy-button";
import { toast } from "@/components/ui/toast";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { MessageMention, MessageMentionLabel } from "@/components/user-message";
import { t } from "../shared/messages.ts";
import { openLocalPath } from "../shared/shell.ts";
import { fileGlyph } from "./fileGlyph.ts";
import { localPathKind } from "./localLinkPath.ts";

// LocalPathLink is a path on the agent's machine, as a chip with the
// file's icon, so it never passes for a web link, and a button to copy the
// path. On a press of its chip, where `open`, the Mac app opens an app or
// a folder and shows any other file in Finder.
export function LocalPathLink({
  path,
  open,
  children,
}: {
  path: string;
  open: boolean;
  children: ReactNode;
}) {
  const kind = localPathKind(path);
  const glyph =
    kind === "app"
      ? AppWindowMacIcon
      : kind === "folder"
        ? Folder01Icon
        : fileGlyph(path.slice(path.lastIndexOf("/") + 1), "");
  const content = (
    <>
      <HugeiconsIcon icon={glyph} strokeWidth={2} aria-hidden />
      <MessageMentionLabel>{children}</MessageMentionLabel>
    </>
  );
  const chip = open ? (
    <MessageMention
      className="max-w-full"
      onClick={() => {
        openLocalPath(path).catch((e: unknown) =>
          toast.add({
            title: t("session.openPathFailed"),
            description: e instanceof Error ? e.message : String(e),
          }),
        );
      }}
    >
      {content}
    </MessageMention>
  ) : (
    <MessageMention className="max-w-full">{content}</MessageMention>
  );
  return (
    <span className="inline-flex max-w-full items-center gap-1 align-middle">
      <Tooltip>
        <TooltipTrigger render={<span className="inline-flex min-w-0 max-w-full" />}>
          {chip}
        </TooltipTrigger>
        <TooltipContent className="break-all">{path}</TooltipContent>
      </Tooltip>
      <CopyButton
        value={path}
        labels={{
          copy: t("session.copyPath"),
          copied: t("devices.copied"),
          failed: t("devices.copyFailed"),
        }}
      />
    </span>
  );
}
