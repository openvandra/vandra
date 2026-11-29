import { StatusMark } from "@/components/status-mark";
import { t } from "../shared/messages.ts";

// CatchingUp says, quietly and past a short wait, that a conversation is
// shown as it was kept while its machine sends what came since.
export function CatchingUp() {
  return (
    <span className="flex size-8 animate-wait-in items-center justify-center">
      <StatusMark role="status" tone="neutral" busy grey label={t("session.catchingUp")} />
    </span>
  );
}
