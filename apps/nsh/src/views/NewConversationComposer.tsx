import {
  Composer,
  ComposerAttachments,
  ComposerButton,
  ComposerEditor,
  ComposerHistoryHint,
  type ComposerPart,
  ComposerPinned,
  type ComposerRef,
  ComposerSpacer,
  type ComposerStatus,
  ComposerSubmit,
  ComposerToolbar,
  type ComposerToolItem,
  ComposerTools,
  ComposerVoice,
  type ComposerVoiceRef,
  Icon,
} from "agentui/native";
import { batch, cleanup, computed, type JSX, keyboardFrame, platform, signal, View } from "nsh";
import { compactControls } from "../client/device-os.ts";
import { composerMessage } from "../composer-suggestions.ts";
import type { dictation } from "../dictation.ts";
import {
  droppedText,
  type FileInput,
  type NativeFiles,
  planPaste,
} from "../pick-composer-files.ts";
import type { MentionSuggestion } from "./mentionSuggestions.ts";
import { sharedText, t } from "./messages.ts";
import type { FollowUpPreference } from "./SettingsPage.tsx";

function voiceStartFailure(cause: unknown): "denied" | "missing" | "unavailable" {
  const name = cause instanceof Error ? cause.name : "";
  const message = cause instanceof Error ? cause.message : String(cause);
  if (name === "NotAllowedError" || /microphone permission was denied/i.test(message)) {
    return "denied";
  }
  if (name === "NotFoundError" || /no microphone is available/i.test(message)) {
    return "missing";
  }
  return "unavailable";
}

export function NewConversationComposer(props: {
  scopeKey?: string;
  actions?: (actions: ComposerRef) => void;
  value: ComposerPart[];
  onValueChange: (value: ComposerPart[]) => void;
  onSubmit: (
    value: ComposerPart[],
    options: { followUp: "send" | "queue" | "steer"; talk: boolean },
  ) => void;
  followUps?: boolean;
  followUpMode?: FollowUpPreference;
  status: ComposerStatus;
  onStop?: () => void;
  disabled?: boolean;
  submitDisabled?: boolean;
  enterSends?: boolean;
  editingQueued?: boolean;
  onCancelEdit?: () => void;
  error?: string;
  /** Takes the error away: its row has a button for it. */
  onErrorDismiss?: () => void;
  suggestions?: MentionSuggestion[];
  onSuggestionPathChange?: (path: string[]) => void;
  onSuggestionQueryChange?: (query: string | null) => void;
  suggestionStatus?: "ready" | "loading" | "failed";
  tools?: JSX.Element;
  measureTools?: boolean;
  trailing?: JSX.Element;
  // pinned and pinnedEnd stay in sight on a phone's second row while the
  // composer is in use, as web's model and context meter do.
  pinned?: () => JSX.Element;
  pinnedEnd?: () => JSX.Element;
  toolItems?: (Omit<ComposerToolItem, "content"> & {
    content?: JSX.Element;
    onPress?: () => void;
  })[];
  onAttach?: (input: FileInput) => void;
  attachLabel?: string;
  attachDisabled?: boolean;
  maxFiles?: number;
  voiceInput?: ReturnType<typeof dictation>;
  history?: readonly string[];
}) {
  const tool = (id: string) => props.toolItems?.find((item) => item.id === id);
  const full = () =>
    props.value.filter((part) => part.attachment).length >= (props.maxFiles ?? Infinity);
  const historyValues = computed(() => props.history?.map((text): ComposerPart[] => [{ text }]));
  return (
    <Each of={[props.scopeKey ?? ""]} key={(id) => id}>
      {() => {
        const revision = signal(0);
        let awaitingClear = false;
        let voice: ComposerVoiceRef | undefined;
        let actions: ComposerRef | undefined;
        let pendingPaste: NativeFiles | undefined;
        const clearPaste = () => {
          pendingPaste = undefined;
        };
        cleanup(clearPaste);
        const finishPaste = () => {
          if (!pendingPaste) return;
          const attachments = pendingPaste;
          clearPaste();
          props.onAttach?.(attachments);
        };
        const receive = (event: NativeFiles) => {
          const text = droppedText(event);
          if (text) actions?.insertText(text);
          else props.onAttach?.(event);
        };
        return (
          <Composer
            testID="message"
            // A phone's options are behind the add button, which the wide screen of
            // one that folds would leave out.
            oneLine={props.measureTools ? false : compactControls() || undefined}
            labels={{
              tools: sharedText("composer.options"),
              // The error's one button. A failed message is sent again from the box.
              retry: sharedText("voice.dismiss"),
              ...(props.attachLabel ? { upload: props.attachLabel } : {}),
            }}
            ref={(ref) => {
              actions = ref;
              props.actions?.(ref);
            }}
            revisionedValue={{ value: props.value, revision: revision() }}
            history={historyValues()}
            onValueChange={(event) =>
              batch(() => {
                revision.set(event.revision);
                // The owner clears the draft only after a successful send. Echo the native
                // clear revision with the retained draft so a failed send can be retried.
                const submitted = awaitingClear && event.value.length === 0;
                awaitingClear = false;
                if (!submitted) {
                  props.onValueChange(event.value);
                  finishPaste();
                }
              })
            }
            onSubmit={({ submission }) => {
              clearPaste();
              awaitingClear = !submission.talk;
              props.onSubmit(submission.value, submission);
            }}
            followUp={props.followUps ? (props.followUpMode ?? "queue") : "send"}
            status={props.status}
            onStop={props.onStop}
            disabled={props.disabled}
            submitDisabled={props.submitDisabled}
            editing={props.editingQueued ? "queued" : "none"}
            cancellable={!!props.onCancelEdit}
            onCancelEdit={() => props.onCancelEdit?.()}
            // An empty message still draws the warning mark; only a message is an error.
            error={props.error || undefined}
            retryable={!!props.onErrorDismiss}
            onRetry={() => props.onErrorDismiss?.()}
            submitOnEnter={platform.os !== "android" && (props.enterSends ?? true)}
            suggestions={props.suggestions?.map(({ execute, ...item }) => ({
              ...item,
              executes: !!execute,
            }))}
            onSuggestionExecute={({ id }) =>
              props.suggestions?.find((item) => item.id === id)?.execute?.()
            }
            suggestionTitles={[
              { trigger: "@", title: "Files and conversations" },
              { trigger: "/", title: "Commands" },
            ]}
            suggestionStatus={props.suggestionStatus}
            onSuggestionQueryChange={({ query }) => props.onSuggestionQueryChange?.(query)}
            onSuggestionPathChange={({ path }) => props.onSuggestionPathChange?.(path)}
            toolItems={props.toolItems?.map(({ onPress, content, ...item }) => ({
              ...item,
              disabled: item.disabled || (platform.idiom === "desktop" && !content && !onPress),
              content: !!content,
            }))}
            renderToolContent={(id) => tool(id)?.content ?? null}
            onToolPress={({ id }) => tool(id)?.onPress?.()}
            pasteBehavior={props.onAttach && !props.attachDisabled && !full() ? "report" : "insert"}
            onPaste={({ paste }) => {
              const body = composerMessage(props.value.filter((part) => !part.attachment));
              const { text, attachments } = planPaste(body, paste);
              if (text && attachments && actions) {
                // Adding files before the editor reports the caption restores the old draft.
                pendingPaste = attachments;
                actions.insertText(text);
                // Replacing an identical selection emits no change.
                if (body.includes(text)) {
                  requestAnimationFrame(() => {
                    if (pendingPaste === attachments) finishPaste();
                  });
                }
                return;
              }
              if (text) actions?.insertText(text);
              if (attachments) props.onAttach?.(attachments);
            }}
            attachable={!!props.onAttach}
            attachDisabled={full() || props.attachDisabled}
            onAttach={() => props.onAttach?.(false)}
            onAddFiles={receive}
            onDropFiles={({ drop }) => receive(drop)}
          >
            <ComposerAttachments />
            <ComposerEditor placeholder={t("composer.placeholder")} />
            <ComposerToolbar>
              <ComposerTools keep>
                <If when={props.onAttach}>
                  <View testID="message-drop">
                    <ComposerButton
                      accessibilityLabel={props.attachLabel ?? "Attach files"}
                      disabled={full() || props.attachDisabled}
                      onPress={() => props.onAttach?.(false)}
                    >
                      <Icon name="Add01" />
                    </ComposerButton>
                  </View>
                </If>
              </ComposerTools>
              <ComposerTools measure={!!props.measureTools} keep={!!props.measureTools}>
                {props.tools}
              </ComposerTools>
              {/* Its words are cut short before they reach what is after it. */}
              <If when={!!props.pinned}>
                <View class="min-w-0 shrink">
                  <ComposerPinned>
                    <View class="min-w-0 shrink overflow-hidden">{props.pinned?.()}</View>
                  </ComposerPinned>
                </View>
              </If>
              <ComposerHistoryHint />
              {/* On one line the toolbar lies over the editor: the spacer keeps
                  the microphone and send at the end, clear of the text. */}
              <If when={!props.measureTools}>
                <ComposerSpacer />
              </If>
              {props.trailing}
              <If when={!!props.pinnedEnd}>
                <View class="shrink-0">
                  <ComposerPinned>{props.pinnedEnd?.()}</ComposerPinned>
                </View>
              </If>
              <If when={props.voiceInput}>
                <ComposerVoice
                  ref={(ref) => {
                    voice = ref;
                  }}
                  transcript={props.voiceInput?.transcript}
                  interim={props.voiceInput?.interim}
                  live={props.voiceInput?.live}
                  maxDuration={props.voiceInput?.maxDuration}
                  holdToTalk
                  holdToTalkDelay={400}
                  keyboardUp={keyboardFrame().height > 0}
                  labels={{
                    record: sharedText("voice.record"),
                    recording: sharedText("voice.recording"),
                    cancel: sharedText("voice.cancel"),
                    finish: sharedText("voice.finish"),
                    listening: sharedText("voice.listening"),
                    failed: sharedText("voice.failed"),
                    retry: sharedText("voice.retry"),
                    slide: sharedText("voice.slide"),
                    release: sharedText("voice.release"),
                    denied: t("voice.denied"),
                    noMicrophone: sharedText("voice.noMicrophone"),
                    unavailable: sharedText("voice.noStart"),
                    dismiss: sharedText("voice.dismiss"),
                    input: sharedText("voice.input"),
                    systemDefault: sharedText("microphone.default"),
                    ready: sharedText("voice.ready"),
                    starting: sharedText("voice.starting"),
                    releaseToSend: sharedText("voice.releaseToSend"),
                    cancelHeld: sharedText("voice.cancel"),
                    edit: sharedText("voice.edit"),
                    releaseToEdit: sharedText("voice.releaseToEdit"),
                    escape: sharedText("voice.escape"),
                  }}
                  onStart={({ take }) =>
                    void props.voiceInput?.onStart().then(
                      (going) => {
                        if (going) voice?.started(take);
                      },
                      (cause) => voice?.startFailed(take, voiceStartFailure(cause)),
                    )
                  }
                  onFinish={({ take }) =>
                    void props.voiceInput?.onFinish().then(
                      (text) => voice?.finished(take, text),
                      () => voice?.finishFailed(take),
                    )
                  }
                  onCancel={() => props.voiceInput?.onCancel()}
                />
              </If>
              <ComposerSubmit />
            </ComposerToolbar>
          </Composer>
        );
      }}
    </Each>
  );
}
