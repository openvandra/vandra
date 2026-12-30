import { Dialog, DialogHeader, DialogTitle } from "agentui/native";
import { cleanup, signal, View } from "nsh";
import type { NativeClient } from "./client/client.ts";
import { FolderBrowser, type FolderBrowserState } from "./client/folder-browser.ts";
import { sharedText } from "./views/messages.ts";
import { ProjectFolders } from "./views/ProjectFolders.tsx";

/** Chooses a folder of the Node it opened on, and adds it as a project. */
export function AddProject(props: {
  client: NativeClient;
  /** The Node's key; the folders stay its own should another be shown. */
  node: string;
  nodeName: string;
  start?: string;
  onAdded?: (path: string) => void;
  onClose: () => void;
  /** Reports late outcomes if the user closed the dialog while adding was in flight. */
  onNotice?: (message: string) => void;
}) {
  const node = props.node;
  const choosing = signal(false);
  const failed = signal("");
  let closed = false;
  const browser = new FolderBrowser(
    (path, hidden, signal) => props.client.listFolders(path, hidden, node, signal),
    (next) => {
      if (!closed) shown.set(next);
    },
    {
      notFound: sharedText("folders.notFound"),
      invalid: sharedText("folders.invalid"),
      failed: sharedText("folders.failed"),
      limit: sharedText("draft.foldersLimit"),
    },
  );
  const shown = signal<FolderBrowserState>(browser.state);
  void browser.open(props.start ?? "");
  cleanup(() => {
    closed = true;
    browser.close();
  });
  const choose = (path: string) => {
    if (choosing()) return;
    choosing.set(true);
    failed.set("");
    void props.client
      .addProject(path, node)
      .then((added) => {
        if (!closed && props.onAdded) props.onAdded(added);
        else if (!closed) props.onClose();
        else props.onNotice?.(`Added project ${added}.`);
      })
      .catch((cause) => {
        const message = cause instanceof Error ? cause.message : String(cause);
        if (!closed) failed.set(message);
        else props.onNotice?.(message);
      })
      .finally(() => {
        if (!closed) choosing.set(false);
      });
  };
  return (
    <Dialog
      open
      size="wide"
      onOpenChange={({ open }) => {
        if (!open) props.onClose();
      }}
    >
      <DialogHeader>
        <DialogTitle text={`${sharedText("folders.title")} · ${props.nodeName}`} />
      </DialogHeader>
      <View testID="add-project-folders" class="min-h-0 flex-1">
        <ProjectFolders
          open
          folder={shown().folder}
          selected={shown().selected}
          hidden={shown().hidden}
          loading={shown().loading}
          choosing={choosing()}
          partial={shown().partial}
          error={failed() || shown().error}
          onRetry={() => {
            failed.set("");
            void browser.retry();
          }}
          onOpenChange={(open) => {
            if (!open) props.onClose();
          }}
          onHiddenChange={(hidden) => void browser.showHidden(hidden)}
          onSelect={(folder) => {
            failed.set("");
            browser.select(folder);
          }}
          onNavigate={(path) => void browser.navigate(path)}
          onLoad={(folder, { signal }) => browser.load(folder, signal)}
          onChoose={choose}
        />
      </View>
    </Dialog>
  );
}
