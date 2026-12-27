import type { Image } from "@vandra/app";
import { CodeBlock, CodeBlockContent, Text, ToolCallData } from "agentui/native";
import { View } from "nsh";
import { liveText } from "../client/live-text.ts";
import { LiveBody } from "./LiveBody.tsx";
import { t } from "./messages.ts";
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
  onLoadMedia?: (blob: string) => void;
}) {
  return (
    <View class="gap-2">
      <If when={props.input}>
        <ToolCallData value={props.input} />
      </If>
      <Text size="xs" tone="muted">
        {props.inputTruncated ? t("tool.inputTruncated") : t("tool.input")}
      </Text>
      <If
        when={liveText(props.source)}
        else={
          <CodeBlock>
            <CodeBlockContent continuous text={props.output ?? t("tool.outputMissing")} />
          </CodeBlock>
        }
      >
        <LiveBody source={props.source} fallback="" />
      </If>
      <TranscriptImages images={props.images} media={props.media} onLoadMedia={props.onLoadMedia} />
      <If when={props.outputTruncated}>
        <Text size="xs" tone="muted">
          {t("tool.outputTruncated")}
        </Text>
      </If>
    </View>
  );
}
