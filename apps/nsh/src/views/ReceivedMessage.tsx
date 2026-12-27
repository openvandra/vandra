import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  Clamp,
} from "agentui/native";
import type { MessageEnvelope } from "../../../web/src/sessions/messageEnvelope.ts";
import { AnswerMarkdown } from "./AnswerMarkdown.tsx";
import { sharedText } from "./messages.ts";

export function ReceivedMessage(props: {
  envelope: MessageEnvelope;
  atMs?: number;
  canOpenParty?: (uri: string) => boolean;
  onOpenParty?: (uri: string) => void;
}) {
  const from = () => props.envelope.from;
  const kind = () =>
    props.envelope.kind === "ask"
      ? "messages.askFrom"
      : props.envelope.kind === "reply"
        ? "messages.replyFrom"
        : "messages.messageFrom";
  const title = () => from().title || from().project || from().agent || sharedText("share.guest");
  const meta = () =>
    [from().project, from().node, props.atMs ? new Date(props.atMs).toLocaleString() : ""]
      .filter(Boolean)
      .join(" · ");
  return (
    <Card size="sm">
      <CardHeader>
        <CardTitle>{`${sharedText(kind())} ${title()}`}</CardTitle>
        <If when={props.onOpenParty && props.canOpenParty?.(from().uri)}>
          <Button
            variant="link"
            size="sm"
            onPress={() => {
              if (props.canOpenParty?.(from().uri)) props.onOpenParty?.(from().uri);
            }}
          >
            {sharedText("guest.open")}
          </Button>
        </If>
        <If when={meta()}>
          <CardDescription>{meta()}</CardDescription>
        </If>
      </CardHeader>
      <CardContent>
        <Clamp lines={6} plain={props.envelope.body}>
          <AnswerMarkdown compact streaming={false} text={props.envelope.body} />
        </Clamp>
      </CardContent>
    </Card>
  );
}
