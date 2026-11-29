import { PanelRightOpenIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { t } from "../shared/messages.ts";

// OpenBeside opens something in the panel beside the conversation.
export function OpenBeside({ onClick }: { onClick: () => void }) {
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button variant="ghost" size="icon-xs" aria-label={t("preview.open")} onClick={onClick} />
        }
      >
        <HugeiconsIcon icon={PanelRightOpenIcon} strokeWidth={2} />
      </TooltipTrigger>
      <TooltipContent>{t("preview.open")}</TooltipContent>
    </Tooltip>
  );
}
