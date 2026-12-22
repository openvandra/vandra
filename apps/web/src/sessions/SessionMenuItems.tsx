import {
  ArrowShrink02Icon,
  CommandLineIcon,
  Copy01Icon,
  Folder01Icon,
  GitCompareIcon,
  Share01Icon,
  SmartPhone01Icon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Agent, NodeIdentity, Session } from "@vandra/app";
import type { ReactNode } from "react";
import {
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
} from "@/components/ui/dropdown-menu";
import { copyPrivateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { compactAction } from "./compact.ts";
import { NodeName } from "./NodeLabel.tsx";
import { resumeCommand } from "./projects.ts";

// SessionAction is what a conversation's menu opens in its page.
export type SessionAction = "handoff" | "share" | "changes";

// SessionMenuItems is a conversation's menu, the same in its header and in
// the sidebar: where it runs (its machine, and its agent process where
// given), what opens in its page (each given only where it can), what
// copies, then more, such as renaming and archiving.
export function SessionMenuItems({
  session,
  agent,
  node,
  process,
  onAction,
  onCompact,
  more,
}: {
  session: Session;
  agent: Agent | undefined;
  node?: NodeIdentity | undefined;
  process?: ReactNode;
  onAction: Partial<Record<SessionAction, () => void>>;
  onCompact: () => void;
  more?: ReactNode;
}) {
  const resume = resumeCommand(session, agent?.resume);
  const copy = (text: string) => void copyPrivateText(text);
  return (
    <>
      {(node || process) && (
        <DropdownMenuGroup>
          {node && (
            <DropdownMenuLabel>
              <NodeName node={node} />
            </DropdownMenuLabel>
          )}
          {process}
        </DropdownMenuGroup>
      )}
      {onAction.handoff && (
        <DropdownMenuItem onClick={onAction.handoff}>
          <HugeiconsIcon icon={SmartPhone01Icon} strokeWidth={2} />
          {t("handoff.action")}
        </DropdownMenuItem>
      )}
      {onAction.share && (
        <DropdownMenuItem onClick={onAction.share}>
          <HugeiconsIcon icon={Share01Icon} strokeWidth={2} />
          {t("share.action")}
        </DropdownMenuItem>
      )}
      {compactAction(session, agent).visible && (
        <DropdownMenuItem onClick={onCompact}>
          <HugeiconsIcon icon={ArrowShrink02Icon} strokeWidth={2} />
          {t("usage.compact")}
        </DropdownMenuItem>
      )}
      {onAction.changes && (
        <DropdownMenuItem onClick={onAction.changes}>
          <HugeiconsIcon icon={GitCompareIcon} strokeWidth={2} />
          {t("changes.title")}
        </DropdownMenuItem>
      )}
      <DropdownMenuSeparator />
      {resume && (
        <DropdownMenuItem onClick={() => copy(resume)}>
          <HugeiconsIcon icon={CommandLineIcon} strokeWidth={2} />
          {t("session.resume", { agent: agent?.name || session.agent })}
        </DropdownMenuItem>
      )}
      {session.cwd && (
        <DropdownMenuItem onClick={() => copy(session.cwd)}>
          <HugeiconsIcon icon={Folder01Icon} strokeWidth={2} />
          {t("session.copyPath")}
        </DropdownMenuItem>
      )}
      {session.native && (
        <DropdownMenuItem onClick={() => copy(session.native)}>
          <HugeiconsIcon icon={Copy01Icon} strokeWidth={2} />
          {t("session.copyId")}
        </DropdownMenuItem>
      )}
      {more && (
        <>
          <DropdownMenuSeparator />
          {more}
        </>
      )}
    </>
  );
}
