import { Clamp } from "@/components/clamp";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { getMessageLocale, t } from "../shared/messages.ts";
import { agentIcon } from "./agentIcon.tsx";
import { lengthLabels } from "./lengthLabels.ts";
import { Markdown } from "./Markdown.tsx";
import { MessagePartyMeta, MessagePartyTitle } from "./MessageParties.tsx";
import type { MessageEnvelope } from "./messageEnvelope.ts";

// ReceivedMessage is what another conversation sent this one: a card
// saying which conversation, where it runs and when, its text cut to a
// few lines.
export function ReceivedMessage({
  envelope,
  timeMs,
}: {
  envelope: MessageEnvelope;
  timeMs?: number;
}) {
  const { from, kind, body } = envelope;
  return (
    <Card size="sm">
      <CardHeader>
        <CardTitle className="flex min-w-0 items-center gap-1 [&_svg]:size-3 [&_svg]:shrink-0">
          {agentIcon(from.agent ?? "")}
          <span className="min-w-0 truncate">
            {t(
              kind === "ask"
                ? "messages.askFrom"
                : kind === "reply"
                  ? "messages.replyFrom"
                  : "messages.messageFrom",
            )}{" "}
            <MessagePartyTitle party={from} />
          </span>
        </CardTitle>
        <CardDescription className="truncate">
          <MessagePartyMeta party={from} project>
            {timeMs !== undefined && (
              <time
                dateTime={new Date(timeMs).toISOString()}
                title={new Date(timeMs).toLocaleString(getMessageLocale())}
              >
                {new Date(timeMs).toLocaleTimeString(getMessageLocale(), {
                  hour: "2-digit",
                  minute: "2-digit",
                })}
              </time>
            )}
          </MessagePartyMeta>
        </CardDescription>
      </CardHeader>
      <CardContent data-received-body="">
        <Clamp
          lines={6}
          labels={{
            more: t("markdown.more"),
            less: t("markdown.less"),
            collapse: t("markdown.collapse"),
            ...lengthLabels,
          }}
        >
          <Markdown text={body} streaming={false} />
        </Clamp>
      </CardContent>
    </Card>
  );
}
