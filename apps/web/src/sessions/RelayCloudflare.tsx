import { Cancel01Icon, Delete02Icon, Unlink02Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { t } from "../shared/messages.ts";
import type { RelayOrigin } from "./cloudflare.ts";

// RelaySourceBadge marks a relay deployed to Cloudflare.
export function RelaySourceBadge({ origin }: { origin: RelayOrigin }) {
  if (origin.kind === "manual") return null;
  return <Badge variant="secondary">{t("relay.cloudflare")}</Badge>;
}

// WorkerRemove removes the Network's Worker from the list, and deletes it
// from the Cloudflare account if asked.
export function WorkerRemove({
  label,
  disabled,
  onRemove,
}: {
  label: string;
  disabled: boolean;
  onRemove: (deleteWorker: boolean) => void;
}) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        disabled={disabled}
        render={<Button variant="ghost" size="icon-sm" aria-label={label} />}
      >
        <HugeiconsIcon icon={Cancel01Icon} strokeWidth={2} />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" sheetTitle={label}>
        <DropdownMenuItem onClick={() => onRemove(false)}>
          <HugeiconsIcon icon={Unlink02Icon} strokeWidth={2} />
          {t("relay.removeRelay")}
        </DropdownMenuItem>
        <DropdownMenuItem variant="destructive" onClick={() => onRemove(true)}>
          <HugeiconsIcon icon={Delete02Icon} strokeWidth={2} />
          {t("relay.deleteWorker")}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
