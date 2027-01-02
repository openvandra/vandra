import type { Image } from "@vandra/app";
import { CodeBlock, CodeBlockContent, Text, ToolCallData } from "agentui/native";
import { platform, View } from "nsh";
import type { AttachmentDownloadState } from "../attachment-downloads.ts";
import { liveText } from "../client/live-text.ts";
import { LiveBody } from "./LiveBody.tsx";
import { t } from "./messages.ts";
import type { ShownFile } from "./shownFiles.ts";
import { TranscriptImages } from "./TranscriptMedia.tsx";
import type { TranscriptMediaState } from "./transcriptMedia.ts";

export function ToolDetails(props: {
  input: string;
  inputTruncated: boolean;
  source?: object;
  output?: string;
  outputTruncated?: boolean;
  images: readonly Image[];
  media?: TranscriptMediaState;
  imageScope?: string;
  onLoadMedia?: (blob: string) => void;
  onDownloadFile?: (file: ShownFile) => void;
  canDownloadFile?: (file: ShownFile) => boolean;
  downloadState?: (blob: string) => AttachmentDownloadState;
  downloadBusy?: () => boolean;
  onClearDownloadError?: (blob: string) => void;
}) {
  const android = platform.os === "android";
  const missing = () => props.output === undefined && !props.images.length;
  const inputLabel = () => (
    <Text size="xs" tone="muted">
      {props.inputTruncated ? t("tool.inputTruncated") : t("tool.input")}
    </Text>
  );
  return (
    <View class="gap-2">
      <If when={android && (props.input || props.inputTruncated)}>{inputLabel()}</If>
      <If when={props.input}>
        <ToolCallData value={props.input} />
      </If>
      <If when={!android}>{inputLabel()}</If>
      <If
        when={liveText(props.source)}
        else={
          <If when={!android || props.output?.trim() || missing()}>
            <CodeBlock testID="tool-output">
              <CodeBlockContent continuous text={props.output ?? t("tool.outputMissing")} />
            </CodeBlock>
          </If>
        }
      >
        <LiveBody source={props.source} fallback="" />
      </If>
      <TranscriptImages
        images={props.images}
        media={props.media}
        scope={props.imageScope}
        onLoadMedia={props.onLoadMedia}
        onDownloadFile={props.onDownloadFile}
        canDownloadFile={props.canDownloadFile}
        downloadState={props.downloadState}
        downloadBusy={props.downloadBusy}
        onClearDownloadError={props.onClearDownloadError}
      />
      <If when={props.outputTruncated}>
        <Text size="xs" tone="muted">
          {t("tool.outputTruncated")}
        </Text>
      </If>
    </View>
  );
}
