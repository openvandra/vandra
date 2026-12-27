import type { Review } from "@vandra/app";
import {
  AgentRequest,
  AgentRequestError,
  AgentRequestTitle,
  Badge,
  Button,
  Chip,
  ChipList,
  CodeBlock,
  CodeBlockContent,
} from "agentui/native";
import { View } from "nsh";
import { sharedText, t } from "./messages.ts";

export function ReviewRequest(props: {
  review: Review;
  pending?: boolean;
  uncertain?: boolean;
  accepted?: boolean;
  error?: string;
  onAnswer?: (allow: boolean) => void;
  onCheck?: () => void;
}) {
  return (
    <AgentRequest
      title={sharedText("sharing.reviewTitle").replace(
        "{name}",
        props.review.guest?.name || sharedText("share.guest"),
      )}
      icon="Shield01"
      header={
        <View class="flex-row items-center gap-1 self-start">
          <AgentRequestTitle>
            {sharedText("sharing.reviewTitle").replace(
              "{name}",
              props.review.guest?.name || sharedText("share.guest"),
            )}
          </AgentRequestTitle>
          <If when={props.review.guest?.anonymous}>
            <Badge variant="outline">{sharedText("guest.anonymous")}</Badge>
          </If>
        </View>
      }
      waiting={props.accepted ? { summary: sharedText("request.waiting") } : undefined}
      onAction={({ index }) => props.onAnswer?.(index === 1)}
      actions={
        props.onAnswer
          ? [
              {
                label: sharedText("sharing.refuse"),
                variant: "ghost",
                disabled: !!(props.pending || props.uncertain || props.accepted),
              },
              {
                label: sharedText("sharing.allow"),
                disabled: !!(props.pending || props.uncertain || props.accepted),
              },
            ]
          : undefined
      }
    >
      <View class="gap-2 pl-6">
        <CodeBlock size="sm" class="rounded-md">
          <CodeBlockContent text={props.review.text} wrap />
        </CodeBlock>
        <If when={props.review.attachments.length}>
          <ChipList>
            <Each of={props.review.attachments}>{(file) => <Chip>{file().name}</Chip>}</Each>
          </ChipList>
        </If>
      </View>
      <If when={props.error}>
        <AgentRequestError>{props.error}</AgentRequestError>
      </If>
      <If when={props.uncertain && props.onCheck}>
        <Button variant="outline" disabled={props.pending} onPress={props.onCheck}>
          {t("devices.checkAgain")}
        </Button>
      </If>
    </AgentRequest>
  );
}
