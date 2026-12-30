// Renders an A2UI card inline inside a Vandra turn with clear AI-content provenance,
// optimistic local-first answered status, failure retry, and read-only guest gating.

import {
  A2uiSurface,
  Badge,
  Button,
  Card,
  CardContent,
  MessageScrollerNear,
  MessageScrollerPart,
  Separator,
  Text,
} from "agentui/native";
import { cleanup, computed, signal, View } from "nsh";
import { t } from "../views/messages.ts";
import { formatActionReply } from "./action.ts";
import type { A2uiReplyController, A2uiSendFn } from "./reply.ts";
import type { A2uiTranscriptEntry } from "./transcript.ts";

export type A2uiTurnContext = {
  scroller: number;
  visible: (id: string, visible: boolean) => void;
  mount: (id: string) => () => void;
  entryFor: (itemId: string) => A2uiTranscriptEntry | undefined;
  controller: A2uiReplyController;
  onRender?: (id: string) => void;
  dismiss: (id: string) => Promise<void>;
  scopeKey: () => string;
  replyMode: () => "view" | "syncing" | "ready";
  sendDisabled?: () => boolean;
  hint: () => string | undefined;
  needsEarlier: (entry: A2uiTranscriptEntry | undefined) => boolean;
  sendReply: A2uiSendFn;
};

export function A2uiTurnCard(props: {
  messageId: string;
  itemId: string;
  context: A2uiTurnContext;
}) {
  return (
    <If when={Boolean(props.context.entryFor(props.itemId))}>
      <MessageScrollerPart
        scroller={props.context.scroller}
        messageId={props.messageId}
        part={props.itemId}
      >
        <Each
          of={[
            `${props.context.scopeKey()}:${props.context.replyMode()}:${props.context.entryFor(props.itemId)?.cardKey}`,
          ]}
          key={(key) => key}
        >
          {() => (
            <MessageScrollerNear
              scroller={props.context.scroller}
              id={props.itemId}
              margin={0}
              initiallyNear
              onNearChange={({ near, id }) => {
                if (id === props.itemId) props.context.visible(id, near);
              }}
            >
              <CardContents context={props.context} itemId={props.itemId} />
            </MessageScrollerNear>
          )}
        </Each>
      </MessageScrollerPart>
    </If>
  );
}

function CardContents(props: { itemId: string; context: A2uiTurnContext }) {
  cleanup(props.context.mount(props.itemId));
  const entry = computed(() => props.context.entryFor(props.itemId));
  const replyKey = () => {
    const current = entry();
    return current ? `${props.context.scopeKey()}:${current.cardKey}` : "";
  };
  const editKey = replyKey();
  const initialEdits =
    props.context.replyMode() !== "view" ? props.context.controller.edits(editKey) : undefined;
  let revision = 0;
  const localRevision = signal(0);
  cleanup(
    props.context.controller.subscribe((key) => {
      if (key === replyKey()) localRevision.set(++revision);
    }),
  );
  const localReply = () => {
    localRevision();
    const key = replyKey();
    return key ? props.context.controller.get(key) : undefined;
  };
  const answeredSummary = () => {
    return entry()?.answeredSummary || localReply()?.summary;
  };
  const needsEarlier = () => props.context.needsEarlier(entry());
  const ready = () => props.context.replyMode() === "ready" && !needsEarlier();
  const locked = () =>
    !ready() ||
    Boolean(props.context.sendDisabled?.()) ||
    !entry()?.messages ||
    Boolean(entry()?.readOnly || entry()?.answeredSummary || localReply());

  const renderDisabled = () => {
    props.context.onRender?.(props.itemId);
    return locked();
  };
  return (
    <If when={Boolean(entry())}>
      <View class="pt-1" testID={`a2ui-card:${entry()!.cardKey}`}>
        <Card size="sm">
          <CardContent>
            <View class="gap-3">
              <View class="flex-row flex-wrap items-center justify-between gap-2">
                <View class="flex-row items-center gap-2">
                  <Badge variant="secondary">AI card</Badge>
                  <Text size="xs" tone="muted">
                    {entry()?.readOnly
                      ? "Report"
                      : props.context.replyMode() === "syncing"
                        ? t("session.catchingUp")
                        : props.context.replyMode() === "view"
                          ? "View-only"
                          : needsEarlier()
                            ? t("session.earlier")
                            : "Sends a normal reply"}
                  </Text>
                </View>
                <If when={Boolean(answeredSummary())}>
                  <Badge variant="outline">
                    {localReply()?.status === "uncertain"
                      ? localReply()?.unverified
                        ? "Not sent"
                        : "Uncertain"
                      : localReply()?.status === "failed"
                        ? "Not sent"
                        : localReply()?.status === "waiting"
                          ? "Waiting"
                          : localReply()?.status === "sending"
                            ? "Sending"
                            : "Answered"}
                  </Badge>
                </If>
              </View>

              <If
                when={Boolean(entry()!.messages)}
                else={
                  <View class="gap-1" testID={`a2ui-error:${entry()!.cardKey}`}>
                    <Text size="xs" tone="muted">
                      {`Could not display interactive card (${entry()!.error || "invalid payload"})`}
                    </Text>
                    <If when={Boolean(entry()!.fallbackText)}>
                      <Text size="sm">{entry()!.fallbackText!}</Text>
                    </If>
                  </View>
                }
              >
                <A2uiSurface
                  messages={entry()!.messages!}
                  batchSizes={entry()!.batchSizes}
                  actionOrigin="AI card"
                  embedded
                  fallback={entry()!.fallbackText}
                  disabled={renderDisabled()}
                  initialEdits={initialEdits}
                  onEditsChange={({ edits }) => {
                    if (!locked() && replyKey() === editKey)
                      props.context.controller.saveEdits(editKey, entry()!, edits);
                  }}
                  onAction={({ action }) => {
                    const { summary, replyText } = formatActionReply(JSON.parse(action));
                    if (locked()) return;
                    props.context.controller.submit(
                      replyKey(),
                      summary,
                      replyText,
                      props.context.sendReply,
                      entry()!.cardKey,
                    );
                  }}
                />
              </If>

              <If when={Boolean(entry()?.messages && props.context.hint())}>
                <Text size="sm" tone="muted">
                  {props.context.hint()}
                </Text>
              </If>
              <If when={Boolean(entry()?.warning)}>
                <Text size="xs" tone="destructive">
                  {entry()?.warning ?? ""}
                </Text>
              </If>
              <If when={Boolean(answeredSummary())}>
                <Separator orientation="horizontal" />
                <View
                  class="flex-row flex-wrap items-center justify-between gap-2"
                  testID={`a2ui-answered:${entry()!.cardKey}`}
                >
                  <View class="flex-1 min-w-0 gap-0.5">
                    <Text size="xs" weight="medium">
                      {`Selected: ${answeredSummary()!}`}
                    </Text>
                    <If when={localReply()?.status === "waiting"}>
                      <Text size="xs" tone="muted">
                        Waiting for the previous message to finish…
                      </Text>
                    </If>
                    <If when={localReply()?.status === "sending"}>
                      <Text size="xs" tone="muted">
                        Sending in background…
                      </Text>
                    </If>
                    <If
                      when={
                        localReply()?.status === "failed" || localReply()?.status === "uncertain"
                      }
                    >
                      <Text size="xs" tone="destructive">
                        {localReply()!.error || "Could not deliver reply"}
                      </Text>
                    </If>
                  </View>
                  <If
                    when={localReply()?.status === "failed" && ready() && !entry()?.answeredSummary}
                  >
                    <Button
                      testID={`a2ui-edit:${entry()!.cardKey}`}
                      variant="ghost"
                      size="xs"
                      onPress={() => {
                        props.context.controller.edit(replyKey(), props.context.dismiss);
                      }}
                    >
                      Edit answer
                    </Button>
                    <Button
                      testID={`a2ui-retry:${entry()!.cardKey}`}
                      variant="outline"
                      size="xs"
                      disabled={Boolean(props.context.sendDisabled?.())}
                      onPress={() => {
                        if (!ready() || props.context.sendDisabled?.()) return;
                        props.context.controller.retry(replyKey(), props.context.sendReply);
                      }}
                    >
                      Retry
                    </Button>
                  </If>
                </View>
              </If>
            </View>
          </CardContent>
        </Card>
      </View>
    </If>
  );
}
