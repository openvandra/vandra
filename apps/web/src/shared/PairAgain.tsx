import { createContext, use } from "react";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { t } from "./messages.ts";

// PairAgainContext takes this browser back to pairing, its saved Network
// kept until another pairing takes its place; undefined where the
// device is the app's, which its Node pairs.
export const PairAgainContext = createContext<(() => void) | undefined>(undefined);

// PairAgain is the way out for a browser its saved Network no longer
// lets in or answers.
export function PairAgain() {
  const pairAgain = use(PairAgainContext);
  if (!pairAgain) return null;
  return (
    <AlertDialog>
      <AlertDialogTrigger render={<Button variant="outline" size="sm" className="w-fit" />}>
        {t("pair.again")}
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t("pair.againTitle")}</AlertDialogTitle>
          <AlertDialogDescription>{t("pair.againHint")}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{t("dialog.cancel")}</AlertDialogCancel>
          <AlertDialogAction onClick={pairAgain}>{t("pair.again")}</AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
