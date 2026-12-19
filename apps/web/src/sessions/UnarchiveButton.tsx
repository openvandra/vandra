import type { AppCommands } from "@vandra/app";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { toast } from "@/components/ui/toast";
import { t } from "../shared/messages.ts";

export function UnarchiveButton({
  commands,
  session,
  title,
}: {
  commands: AppCommands;
  session: string;
  title: string;
}) {
  const [busy, setBusy] = useState(false);
  const restore = async () => {
    setBusy(true);
    try {
      const out = await commands.unarchive(session);
      if (!out.accepted) toast.add({ title: t("command.rejected", { message: out.message }) });
    } catch (err) {
      toast.add({ title: t("command.rejected", { message: String(err) }) });
    } finally {
      setBusy(false);
    }
  };
  return (
    <Button
      aria-label={t("session.addToSidebarTitle", { title })}
      variant="ghost"
      size="xs"
      disabled={busy}
      onClick={restore}
    >
      {t("session.addToSidebar")}
    </Button>
  );
}
