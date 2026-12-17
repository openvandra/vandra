import { PencilEdit02Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { UserMessageAction } from "@/components/user-message";
import type { Unsent } from "../node/keptCommands.ts";
import { t } from "../shared/messages.ts";
import { UserMessage } from "./UserMessage.tsx";
import { unsentEntry } from "./unsent.ts";

// PendingMessage is a message sent that its machine has yet to take, where
// it will show once taken: on its way, or, with waiting, the machine's
// name, waiting for it to be in reach. onEdit takes it back to edit.
export function PendingMessage({
  unsent,
  waiting,
  onEdit,
}: {
  unsent: Unsent;
  waiting?: string | undefined;
  onEdit?: () => void;
}) {
  return (
    <UserMessage
      entry={unsentEntry(unsent)}
      footerShown
      footer={
        <>
          <span role="status">
            {waiting !== undefined
              ? t("unsent.waiting", { name: waiting })
              : unsent.full
                ? t("unsent.full")
                : t("unsent.sending")}
          </span>
          {onEdit && (
            <UserMessageAction label={t("queue.edit")} onClick={onEdit}>
              <HugeiconsIcon icon={PencilEdit02Icon} strokeWidth={2} />
            </UserMessageAction>
          )}
        </>
      }
    />
  );
}
