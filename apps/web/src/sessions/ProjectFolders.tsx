import type { CommandOutcome, Remote } from "@openvandra/keywire/state";
import {
  type ComponentProps,
  useEffect,
  useId,
  useMemo,
  useState,
  useSyncExternalStore,
} from "react";
import {
  FolderPicker,
  type FolderPickerLabels,
  FolderPickerPanel,
} from "@/components/folder-picker";
import { Button } from "@/components/ui/button";
import { DialogFooter } from "@/components/ui/dialog";
import { FieldLabel } from "@/components/ui/field";
import { Switch } from "@/components/ui/switch";
import { focusOnOpen } from "../shared/focusOnOpen.ts";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { readColumnWidths, rememberColumnWidths } from "./columnWidths.ts";
import { crumbs, folderPath } from "./folders.ts";
import { projectFolders } from "./projectFolders.ts";

export function ProjectFolders({
  client,
  start,
  onOpenPath,
  onClose,
  onCancel,
}: {
  client: Remote;
  start: string;
  onOpenPath: (path: string) => Promise<CommandOutcome>;
  onClose: () => void;
  // With its own cancel action, the picker owns its dialog or touch page.
  onCancel?: () => void;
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
  const masked = useMasking();
  if (masked)
    return (
      <Button variant="outline" onClick={onCancel ?? onClose}>
        {t("dialog.cancel")}
      </Button>
    );
  const picker = {
    status: (
      <>
        <FieldLabel htmlFor={id}>
          <Switch
            id={id}
            checked={state.hidden}
            disabled={state.choosing}
            onCheckedChange={(hidden) => void navigation.showHidden(hidden)}
          />
          {t("folders.hidden")}
        </FieldLabel>
        {state.error && (
          <span role="alert" className="text-destructive">
            {privateText(state.error, masked)}
          </span>
        )}
        {state.partial && <span>{t("folders.partial")}</span>}
      </>
    ),
    autoFocus: focusOnOpen(),
    defaultColumnWidths: widths,
    onColumnWidthsChange: rememberColumnWidths,
    folder: state.folder,
    pathOf: (folder) => folderPath(folder.id),
    path: crumbs(state.folder.id)
      .slice(0, -1)
      .map((crumb) => ({
        label: crumb.name,
        onSelect: () => void navigation.navigate(crumb.path),
      })),
    selected: state.selected,
    onSelect: navigation.select,
    onLoad: navigation.load,
    onNavigate: (path) => void navigation.navigate(path),
    className: "min-h-0 flex-1",
    canChoose: (folder) => !state.loading && !state.choosing && !!folderPath(folder.id),
    onChoose: (folder) => void navigation.choose(folder, onOpenPath, onClose),
    labels: {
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
    } satisfies FolderPickerLabels,
  } satisfies ComponentProps<typeof FolderPickerPanel>;
  return onCancel ? (
    <FolderPicker
      {...picker}
      open
      onOpenChange={(open) => {
        if (!open) onCancel();
      }}
    />
  ) : (
    <FolderPickerPanel {...picker} footer={<DialogFooter />} onCancel={onClose} />
  );
}
