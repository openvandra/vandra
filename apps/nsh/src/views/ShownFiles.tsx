import {
  Attachment,
  AttachmentAction,
  AttachmentActions,
  AttachmentContent,
  AttachmentDescription,
  AttachmentGroup,
  AttachmentMedia,
  AttachmentTitle,
  AttachmentTrigger,
  Icon,
} from "agentui/native";
import { View } from "nsh";
import type { AttachmentDownloadState } from "../attachment-downloads.ts";
import { attachmentIconName, canPreviewAttachment } from "./attachmentPreview.ts";
import { t } from "./messages.ts";
import type { ShownFile, ShownMedia } from "./shownFiles.ts";
import { TranscriptImages } from "./TranscriptImages.tsx";
import { formatMediaBytes, type TranscriptMediaState } from "./transcriptMedia.ts";

export function shownFileDescription(file: Pick<ShownFile, "mediaType" | "size">): string {
  const size = formatMediaBytes(file.size);
  return file.mediaType.startsWith("video/") ? `${size} · ${t("media.videoUnsupported")}` : size;
}

export function ShownFiles(props: {
  media: readonly ShownMedia[];
  files: readonly ShownFile[];
  sources?: TranscriptMediaState;
  imageScope?: string;
  onLoadMedia?: (blob: string) => void;
  onDownload?: (file: ShownFile) => void;
  canDownload?: (file: ShownFile) => boolean;
  onPreview?: (file: ShownFile) => void;
  downloadState?: (blob: string) => AttachmentDownloadState;
  downloadBusy?: () => boolean;
  onClearDownloadError?: (blob: string) => void;
}) {
  const canLoadShownMedia = () =>
    !props.canDownload || props.media.some((entry) => props.canDownload!(entry));
  return (
    <View class="gap-2">
      <TranscriptImages
        images={props.media}
        media={props.sources}
        scope={props.imageScope}
        onLoadMedia={canLoadShownMedia() ? props.onLoadMedia : undefined}
        onDownloadFile={props.onDownload}
        canDownloadFile={props.canDownload}
        downloadState={props.downloadState}
        downloadBusy={props.downloadBusy}
        onClearDownloadError={props.onClearDownloadError}
      />
      <If when={props.files.length > 0}>
        <AttachmentGroup>
          <Each of={props.files} key={(file) => file.blob}>
            {(file) => {
              const downloadable = () =>
                Boolean(props.onDownload) && (!props.canDownload || props.canDownload(file()));
              const previewable = () => Boolean(props.onPreview) && canPreviewAttachment(file());
              const download = () =>
                props.downloadState?.(file().blob) ?? { status: "idle" as const };
              const active = () =>
                download().status === "downloading" || download().status === "saving";
              const disabled = () => Boolean(props.downloadBusy?.()) || active();
              const description = () => {
                const state = download();
                const size = formatMediaBytes(file().size);
                if (state.status === "downloading") return `${size} · ${t("file.downloading")}`;
                if (state.status === "saving") return `${size} · ${t("file.saving")}`;
                if (state.status === "error") return `${size} · ${state.message}`;
                return shownFileDescription(file());
              };
              return (
                <Attachment
                  size="sm"
                  state={active() ? "processing" : download().status === "error" ? "error" : "done"}
                >
                  <AttachmentMedia>
                    <Icon name={attachmentIconName(file())} size="sm" />
                  </AttachmentMedia>
                  <AttachmentContent>
                    <AttachmentTitle>{file().name}</AttachmentTitle>
                    <AttachmentDescription>{description()}</AttachmentDescription>
                  </AttachmentContent>
                  <If
                    when={previewable()}
                    else={
                      <If when={downloadable()}>
                        <AttachmentTrigger
                          accessibilityLabel={`${t("file.download")} ${file().name}`}
                          disabled={disabled()}
                          onPress={() => props.onDownload?.(file())}
                        />
                      </If>
                    }
                  >
                    <AttachmentTrigger
                      accessibilityLabel={`${t("file.preview")} ${file().name}`}
                      onPress={() => props.onPreview?.(file())}
                    />
                  </If>
                  <If when={previewable() && downloadable()}>
                    <AttachmentActions>
                      <AttachmentAction
                        accessibilityLabel={`${t("file.download")} ${file().name}`}
                        disabled={disabled()}
                        busy={active()}
                        onPress={() => props.onDownload?.(file())}
                      >
                        <Icon name="Download01" size="sm" />
                      </AttachmentAction>
                    </AttachmentActions>
                  </If>
                </Attachment>
              );
            }}
          </Each>
        </AttachmentGroup>
      </If>
    </View>
  );
}
