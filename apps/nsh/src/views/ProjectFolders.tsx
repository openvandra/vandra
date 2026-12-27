import {
  Button,
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
  FolderPickerPanel,
  type FolderPickerPanelRef,
  Switch,
  type ViewerFile,
} from "agentui/native";
import { cleanup, effect, signal, View } from "nsh";
import { sharedText, t } from "./messages.ts";

export function ProjectFolders(props: {
  open: boolean;
  folder: ViewerFile;
  selected?: string | null;
  hidden: boolean;
  loading?: boolean;
  choosing?: boolean;
  partial?: boolean;
  error?: string;
  onRetry?: () => void;
  onOpenChange: (open: boolean) => void;
  onHiddenChange: (hidden: boolean) => void;
  onSelect: (folder: ViewerFile) => void;
  onNavigate: (path: string) => void;
  onLoad: (folder: ViewerFile, options: { signal: AbortSignal }) => Promise<void> | void;
  onChoose: (path: string) => void;
}) {
  let panel: FolderPickerPanelRef | undefined;
  const loads = new Map<string, AbortController>();
  const loadError = signal("");
  const cancel = () => {
    for (const load of loads.values()) load.abort();
    loads.clear();
  };
  cleanup(cancel);
  effect(() => {
    if (!props.open) {
      cancel();
      loadError.set("");
    }
  });
  const load = async (folder: ViewerFile) => {
    if (loads.has(folder.id)) return;
    if (loads.size >= 8) {
      panel?.loaded(folder.id);
      loadError.set("Wait for a folder to finish loading and try again.");
      return;
    }
    loadError.set("");
    const controller = new AbortController();
    loads.set(folder.id, controller);
    try {
      await props.onLoad(folder, { signal: controller.signal });
    } catch {
      if (!controller.signal.aborted) loadError.set("Unable to load this folder.");
    } finally {
      if (loads.get(folder.id) === controller) {
        loads.delete(folder.id);
        panel?.loaded(folder.id);
      }
    }
  };
  return (
    <View class="flex-1 gap-3">
      <Field orientation="horizontal">
        <FieldLabel text={sharedText("folders.hidden")} />
        <Switch
          checked={props.hidden}
          onCheckedChange={(event) => props.onHiddenChange(event.checked)}
        />
      </Field>
      <If when={props.error || loadError()}>
        <View class="flex-row items-center gap-2">
          <FieldError>{props.error || loadError()}</FieldError>
          <If when={props.onRetry && !props.loading}>
            <Button
              testID="folders-retry"
              size="sm"
              variant="outline"
              onPress={() => {
                loadError.set("");
                props.onRetry?.();
              }}
            >
              {t("dialog.retry")}
            </Button>
          </If>
        </View>
      </If>
      <If when={props.partial}>
        <FieldDescription>{sharedText("folders.partial")}</FieldDescription>
      </If>
      <If when={props.open}>
        <FolderPickerPanel
          ref={(ref) => {
            panel = ref;
          }}
          onOpenChange={({ open }) => props.onOpenChange(open)}
          folder={props.folder}
          selected={props.selected}
          onSelect={({ folder }) => props.onSelect(folder)}
          onNavigate={({ path }) => props.onNavigate(path)}
          onLoad={({ folder }) => void load(folder)}
          onAbortLoad={({ id }) => {
            loads.get(id)?.abort();
            loads.delete(id);
          }}
          onChoose={({ folder }) => {
            if (folder.id && !props.loading && !props.choosing) props.onChoose(folder.id);
          }}
          choosable={!!(props.selected ?? props.folder.id) && !props.loading && !props.choosing}
          labels={{
            title: sharedText("folders.title"),
            choose: sharedText(props.choosing ? "folders.choosing" : "draft.chooseFolder"),
            cancel: sharedText("dialog.cancel"),
            path: sharedText("folders.path"),
          }}
        />
      </If>
    </View>
  );
}
