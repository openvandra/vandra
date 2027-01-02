import type { Attachment, Item, Request } from "@vandra/app";
import { AgentAppDock, Button, Text } from "agentui/native";
import { signal, View } from "nsh";
import type { AttachmentDownloadState } from "../attachment-downloads.ts";
import { sharedText } from "./messages.ts";
import { SessionView } from "./SessionView.tsx";
import { type ShareScope, selectedShareIds, toggleShareSelection } from "./shareValidation.ts";
import type { ShownFile } from "./shownFiles.ts";
import type { TranscriptMediaState } from "./transcriptMedia.ts";
import { WorkspaceChoice } from "./WorkspaceChoice.tsx";

export function ShareSelection(props: {
  items: Item[];
  requests?: Request[];
  attachments?: Readonly<Record<string, readonly Attachment[]>>;
  media?: TranscriptMediaState;
  onLoadMedia?: (blob: string) => void;
  onDownloadFile?: (file: ShownFile) => void;
  canDownloadFile?: (file: ShownFile) => boolean;
  onPreviewFile?: (file: ShownFile) => void;
  downloadState?: (blob: string) => AttachmentDownloadState;
  downloadBusy?: () => boolean;
  onClearDownloadError?: (blob: string) => void;
  moreHistory?: boolean;
  loadingHistory?: boolean;
  historyLimited?: boolean;
  connected?: boolean;
  onLoadEarlier?: () => void;
  initialMode?: "from" | "range" | "pick";
  onCancel: () => void;
  onSelect: (scope: ShareScope) => void;
}) {
  const mode = signal(props.initialMode ?? "range");
  const ids = signal<string[]>([]);
  const selected = () =>
    selectedShareIds(props.items, ids(), mode() === "range" ? "range" : "pick");
  const toggle = (id: string) =>
    ids.set(mode() === "from" ? [id] : toggleShareSelection(ids(), id, mode() as "range" | "pick"));
  return (
    // The transcript takes the height that is left, so its parent must have one.
    <View class="w-full flex-1 min-h-0">
      <View class="gap-2 p-4">
        <Text>{sharedText("share.selection")}</Text>
        <WorkspaceChoice
          testID="share-mode"
          title={sharedText("share.scope")}
          value={mode()}
          items={[
            { value: "from", label: sharedText("guest.from") },
            { value: "range", label: sharedText("share.range") },
            { value: "pick", label: sharedText("share.pick") },
          ]}
          onValueChange={(value) => {
            mode.set(value as "from" | "range" | "pick");
            ids.set([]);
          }}
        />
      </View>
      <SessionView
        items={props.items}
        requests={props.requests ?? []}
        attachments={props.attachments}
        media={props.media}
        onLoadMedia={props.onLoadMedia}
        onDownloadFile={props.onDownloadFile}
        canDownloadFile={props.canDownloadFile}
        onPreviewFile={props.onPreviewFile}
        downloadState={props.downloadState}
        downloadBusy={props.downloadBusy}
        onClearDownloadError={props.onClearDownloadError}
        running={false}
        connected={props.connected ?? true}
        moreHistory={!!props.moreHistory && !!props.onLoadEarlier}
        loadingHistory={!!props.loadingHistory}
        historyLimited={!!props.historyLimited}
        onLoadEarlier={() => props.onLoadEarlier?.()}
        selection={{
          mode: mode(),
          selected: selected(),
          full: mode() === "pick" && ids().length >= 512,
          onToggle: toggle,
        }}
      />
      <AgentAppDock>
        <View class="flex-row gap-2">
          <Text>{sharedText("share.selected").replace("{n}", String(selected().length))}</Text>
          <Button variant="outline" onPress={props.onCancel}>
            {sharedText("dialog.cancel")}
          </Button>
          <Button
            disabled={!selected().length}
            onPress={() => {
              const m = mode();
              const picked = selected();
              if (picked.length)
                props.onSelect(
                  m === "from" ? { kind: "from", id: picked[0]! } : { kind: m, ids: picked },
                );
            }}
          >
            {sharedText("share.action")}
          </Button>
        </View>
      </AgentAppDock>
    </View>
  );
}
