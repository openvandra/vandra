import { useState } from "react";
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
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectLabel,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { t } from "../shared/messages.ts";
import type { QuotaSession, QuotaSource, QuotaTab } from "./quotaSources.ts";

// OtherAgentDialog moves a session to another agent's source, chosen and
// confirmed: its turns are answered by that agent's default model.
export function OtherAgentDialog({
  session,
  sources,
  tabs,
  onClose,
  onConfirm,
}: {
  session: QuotaSession | undefined;
  // sources are those of other agents it may move to.
  sources: QuotaSource[];
  tabs: QuotaTab[];
  onClose: () => void;
  onConfirm: (to: QuotaSource) => void;
}) {
  const [chosen, setChosen] = useState<string | null>(null);
  const to = sources.find((s) => s.id === chosen);
  const groups = tabs
    .map((tab) => ({ tab, sources: sources.filter((s) => s.agent === tab.agent) }))
    .filter((g) => g.sources.length > 0);
  const label = (s: QuotaSource) =>
    `${tabs.find((tab) => tab.agent === s.agent)?.name ?? s.agent} · ${s.name}`;
  return (
    <AlertDialog
      open={session !== undefined}
      onOpenChange={(open) => {
        if (open) return;
        setChosen(null);
        onClose();
      }}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t("quota.otherAgentTitle")}</AlertDialogTitle>
          <AlertDialogDescription>{session?.title || session?.id}</AlertDialogDescription>
        </AlertDialogHeader>
        <Select
          items={sources.map((s) => ({ value: s.id, label: label(s) }))}
          value={chosen}
          onValueChange={(v) => setChosen(typeof v === "string" ? v : null)}
        >
          <SelectTrigger className="w-full">
            <SelectValue placeholder={t("quota.chooseSource")} />
          </SelectTrigger>
          <SelectContent>
            {groups.map((g) => (
              <SelectGroup key={g.tab.agent}>
                <SelectLabel>{g.tab.name}</SelectLabel>
                {g.sources.map((s) => (
                  <SelectItem key={s.id} value={s.id}>
                    {label(s)}
                  </SelectItem>
                ))}
              </SelectGroup>
            ))}
          </SelectContent>
        </Select>
        <AlertDialogFooter>
          <AlertDialogCancel>{t("dialog.cancel")}</AlertDialogCancel>
          <AlertDialogAction
            disabled={!to}
            onClick={() => {
              if (to) onConfirm(to);
              setChosen(null);
            }}
          >
            {t("quota.switch")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
