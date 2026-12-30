import {
  Attachment,
  AttachmentContent,
  AttachmentDescription,
  AttachmentGroup,
  AttachmentMedia,
  AttachmentTitle,
  AttachmentTrigger,
  Icon,
} from "agentui/native";
import { View } from "nsh";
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
  onLoadMedia?: (blob: string) => void;
  onDownload?: (file: ShownFile) => void;
}) {
  return (
    <View class="gap-2">
      <TranscriptImages
        images={props.media}
        media={props.sources}
        onLoadMedia={props.onLoadMedia}
      />
      <If when={props.files.length > 0}>
        <AttachmentGroup>
          <Each of={props.files} key={(file) => file.blob}>
            {(file) => (
              <Attachment size="sm">
                <AttachmentMedia>
                  <If when={file().mediaType.startsWith("video/")}>
                    <Icon name="FileVideo" size="sm" />
                  </If>
                </AttachmentMedia>
                <AttachmentContent>
                  <AttachmentTitle>{file().name}</AttachmentTitle>
                  <AttachmentDescription>{shownFileDescription(file())}</AttachmentDescription>
                </AttachmentContent>
                <If when={props.onDownload}>
                  <AttachmentTrigger
                    accessibilityLabel={`${t("file.download")} ${file().name}`}
                    onPress={() => props.onDownload?.(file())}
                  />
                </If>
              </Attachment>
            )}
          </Each>
        </AttachmentGroup>
      </If>
    </View>
  );
}
