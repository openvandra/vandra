import { Folder01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import { type AppCommands, decodeScratch, SCRATCH } from "@vandra/app";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { useCollection } from "../node/hooks.ts";
import { useDialogFocus } from "../shared/focusOnOpen.ts";
import { MaskedFolder, useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { ProjectFolders } from "./ProjectFolders.tsx";

// ScratchPlace shows where a Node makes the folders of conversations in no
// project, and chooses another.
export function ScratchPlace({ client, commands }: { client: Remote; commands: AppCommands }) {
  const [open, setOpen] = useState(false);
  const row = useCollection(client, SCRATCH)?.find((r) => r.id === SCRATCH);
  const masked = useMasking();
  const path = row ? decodeScratch(row.data).path : "";
  const dialogFocus = useDialogFocus();
  if (!path) return null;
  return (
    <>
      <Button
        variant="ghost"
        size="xs"
        className="min-w-0 text-muted-foreground"
        title={masked ? undefined : path}
        aria-label={t("scratch.label", { path: masked ? "***" : path })}
        onClick={() => setOpen(true)}
      >
        <HugeiconsIcon icon={Folder01Icon} strokeWidth={2} />
        <span className="truncate">
          <MaskedFolder name={path.split(/[/\\]/).at(-1) || path} path={path} />
        </span>
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        {open && (
          <DialogContent
            {...dialogFocus}
            closeLabel={t("folders.close")}
            aria-describedby={undefined}
            size="wide"
          >
            <DialogTitle className="sr-only">{t("scratch.title")}</DialogTitle>
            <ProjectFolders
              client={client}
              start={path}
              onOpenPath={(chosen) => commands.setScratch(chosen)}
              onClose={() => setOpen(false)}
            />
          </DialogContent>
        )}
      </Dialog>
    </>
  );
}
