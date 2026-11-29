import type { CommandOutcome, Remote } from "@bowl42/keywire/state";
import { useEffect, useId, useMemo, useState, useSyncExternalStore } from "react";
import { type FolderPickerLabels, FolderPickerPanel } from "@/components/folder-picker";
import { DialogFooter } from "@/components/ui/dialog";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Switch } from "@/components/ui/switch";
import { focusOnOpen } from "../shared/focusOnOpen.ts";
import { t } from "../shared/messages.ts";
import { readColumnWidths, rememberColumnWidths } from "./columnWidths.ts";
import { crumbs, folderPath } from "./folders.ts";
import { projectFolders } from "./projectFolders.ts";

export function ProjectFolders({
  client,
  start,
  onOpenPath,
  onClose,
}: {
  client: Remote;
  start: string;
  onOpenPath: (path: string) => Promise<CommandOutcome>;
  onClose: () => void;
}) {
  const navigation = useMemo(() => projectFolders(client), [client]);
  const [widths] = useState(readColumnWidths);
  const state = useSyncExternalStore(
    navigation.subscribe,
    navigation.getSnapshot,
    navigation.getSnapshot,
  );
  useEffect(() => {
    void navigation.open(start);
    return navigation.close;
  }, [navigation, start]);
  const id = useId();
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3">
      <Field orientation="horizontal">
        <Switch
          id={id}
          checked={state.hidden}
          disabled={state.choosing}
          onCheckedChange={(hidden) => void navigation.showHidden(hidden)}
        />
        <FieldLabel htmlFor={id}>{t("folders.hidden")}</FieldLabel>
      </Field>
      {state.error && <FieldError>{state.error}</FieldError>}
      {state.partial && <FieldDescription>{t("folders.partial")}</FieldDescription>}
      <FolderPickerPanel
        autoFocus={focusOnOpen()}
        defaultColumnWidths={widths}
        onColumnWidthsChange={rememberColumnWidths}
        folder={state.folder}
        pathOf={(folder) => folderPath(folder.id)}
        path={crumbs(state.folder.id)
          .slice(0, -1)
          .map((crumb) => ({
            label: crumb.name,
            onSelect: () => void navigation.navigate(crumb.path),
          }))}
        selected={state.selected}
        onSelect={navigation.select}
        onLoad={navigation.load}
        onNavigate={(path) => void navigation.navigate(path)}
        className="min-h-0 flex-1"
        footer={<DialogFooter />}
        canChoose={(folder) => !state.loading && !state.choosing && !!folderPath(folder.id)}
        onChoose={(folder) => void navigation.choose(folder, onOpenPath, onClose)}
        onCancel={onClose}
        labels={
          {
            title: t("folders.title"),
            choose: t(state.choosing ? "folders.choosing" : "draft.chooseFolder"),
            cancel: t("dialog.cancel"),
            path: t("folders.path"),
            pathPlaceholder: t("folders.pathPlaceholder"),
            newFolder: t("folders.newFolder"),
            folderName: t("folders.folderName"),
            places: t("folders.places"),
            createFailed: t("folders.createFailed"),
            loading: t("folders.loading"),
            empty: t("folders.empty"),
            picked: (path) => t("draft.folderPicked", { path }),
          } satisfies FolderPickerLabels
        }
      />
    </div>
  );
}
