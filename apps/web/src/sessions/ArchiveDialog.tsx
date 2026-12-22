import type { Session } from "@vandra/app";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Masked, MaskedTitle } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { sessionHeading } from "./projects.ts";

export function ArchiveDialog({
  open,
  review,
  onClose,
  onConfirm,
}: {
  open: boolean;
  review?: { running: boolean; descendants: Session[] } | undefined;
  onClose(): void;
  onConfirm(): void;
}) {
  const descendants = review?.descendants ?? [];
  const cascade = descendants.length > 0;
  const running = review?.running ?? true;
  return (
    <AlertDialog open={open} onOpenChange={(open) => !open && onClose()}>
      <AlertDialogContent {...(cascade ? {} : { "aria-describedby": undefined })}>
        <AlertDialogHeader>
          <AlertDialogTitle>
            {running ? t("session.stopArchiveTitle") : t("session.cascadeTitle")}
          </AlertDialogTitle>
          {cascade && <AlertDialogDescription>{t("session.cascadeHelp")}</AlertDialogDescription>}
        </AlertDialogHeader>
        {cascade && (
          <ul className="grid max-h-[min(--spacing(80),40dvh)] min-w-0 gap-3 overflow-y-auto text-sm">
            {descendants.map((row) => (
              <li key={row.id} className="min-w-0 wrap-anywhere">
                <MaskedTitle {...sessionHeading(row)} />
                <div className="font-mono text-xs text-muted-foreground">
                  <Masked value={row.id} />
                </div>
              </li>
            ))}
          </ul>
        )}
        <AlertDialogFooter>
          <AlertDialogCancel>{t("dialog.cancel")}</AlertDialogCancel>
          <AlertDialogAction variant="destructive" onClick={onConfirm}>
            {cascade ? t("session.archiveTogether") : t("session.stopArchive")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
