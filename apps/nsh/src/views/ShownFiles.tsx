import {
  Attachment,
  AttachmentContent,
  AttachmentDescription,
  AttachmentGroup,
  AttachmentMedia,
  AttachmentTitle,
  AttachmentTrigger,
} from "agentui/native";
import { View } from "nsh";
import { t } from "./messages.ts";
import type { ShownFile, ShownMedia } from "./shownFiles.ts";
import { TranscriptImages } from "./TranscriptImages.tsx";
import type { TranscriptMediaState } from "./transcriptMedia.ts";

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
                <AttachmentMedia />
                <AttachmentContent>
                  <AttachmentTitle>{file().name}</AttachmentTitle>
                  <AttachmentDescription>{`${file().size} B`}</AttachmentDescription>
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
