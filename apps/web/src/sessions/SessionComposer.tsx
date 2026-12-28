import type { CommandOutcome, Remote } from "@openvandra/keywire/state";
import type { SentFile } from "@vandra/app";
import {
  type ReactNode,
  type Ref,
  useCallback,
  useContext,
  useEffect,
  useEffectEvent,
  useId,
  useImperativeHandle,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import type {
  ComposerActions,
  ComposerLabels,
  ComposerTakeoverLabels,
} from "@/components/composer";
import {
  Composer,
  ComposerAttach,
  ComposerAttachFiles,
  ComposerAttachments,
  ComposerEditor,
  type ComposerFollowUp,
  ComposerHistoryHint,
  ComposerSubmit,
  ComposerTakeover,
  ComposerToolbar,
  type ComposerValue,
} from "@/components/composer";
import { failedCode, type MessageFile } from "../node/keptCommands.ts";
import { contentLang } from "../shared/contentLang.ts";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import { askToNotify, desktopWindow } from "../shared/shell.ts";
import {
  attachmentsOf,
  chips,
  messageFiles,
  placeFiles,
  queueable,
  ready,
  type Uploader,
  useUploads,
} from "./attachments.ts";
import { ComposerDictation, useVoice } from "./ComposerDictation.tsx";
import { ComposerFocusCovered } from "./composerFocus.ts";
import { draftGeneration, keepDraft, takeDraft } from "./drafts.ts";
import { MentionLook } from "./MentionLook.tsx";
import { markdownProps } from "./markdownProps.ts";
import { StartOpener, StartPicker } from "./StartPicker.tsx";
import { said } from "./said.ts";
import { uncertainCode } from "./startConversation.ts";
import { type Failed, uploadFailure } from "./uploadFailure.ts";
import { useEnterSends } from "./useEnterSends.ts";

export type ComposerStatus = "ready" | "running" | "stopping";

// SessionComposerHandle loads a message into the composer, after any draft.
// Files yet uploaded come too, as data, and are uploaded again.
export type SessionComposerHandle = {
  load: (text: string, attachments: SentFile[], waiting?: { name: string; data: Blob }[]) => void;
  // edit puts a sent or queued message in the box in the draft's place, kept
  // to be put back if the edit is cancelled (editing).
  edit: (text: string, attachments: SentFile[]) => void;
  // cancelEdit restores the draft that edit set aside.
  cancelEdit: () => void;
};

// ComposerState is a message box's draft, its files, and its sending:
// one for each session, for every box that edits it.
export type ComposerState = ReturnType<typeof useComposerState>;

// useComposerState holds a session's draft for the boxes that show it.
// With keep, the box's key, the draft is kept while it is away.
export function useComposerState(
  upload?: Uploader,
  uploadScope?: string,
  machine = "",
  keep?: string,
) {
  const generation = useRef<ReturnType<typeof draftGeneration> | null>(null);
  if (!generation.current) generation.current = draftGeneration(keep);
  const [kept] = useState(() => (keep ? takeDraft(keep) : undefined));
  // The draft lives outside React state, so a keystroke renders only the
  // boxes that show it, not the conversation that holds them.
  const [draft] = useState(() => newDraft(kept?.value));
  const [failure, setFailure] = useState<Failed>();
  const failed = useCallback(
    (err: Failed) => uploadFailure(err, machine) ?? t("files.failed"),
    [machine],
  );
  const files = useUploads(upload ?? noUpload, failed, uploadScope, kept?.uploads);
  const uploads = useRef(files.uploads);
  uploads.current = files.uploads;
  // Shared across every composer box viewing this session (main + image overlay)
  // so editing a message never loses the pre-edit draft or its uploads.
  const beforeEdit = useRef<ComposerValue>([]);
  const pendingEdit = useRef<ComposerValue>([]);
  const editToken = useRef(0);
  const editingActive = useRef(false);
  const persistNow = useCallback(
    (value: ComposerValue, edit: boolean) => {
      if (!keep) return;
      generation.current = keepDraft(
        keep,
        { value, uploads: uploads.current },
        generation.current!,
        edit,
      );
    },
    [keep],
  );
  // releaseEdit ends edit mode when the edited queued message leaves the queue,
  // keeping both any pre-edit draft/uploads and the visible text as a normal
  // draft while invalidating any pending save completion.
  const releaseEdit = useCallback(() => {
    const next = releaseEditTransition({
      editing: editingActive.current,
      token: editToken.current,
      current: draft.get(),
      savedDraft: beforeEdit.current,
      pendingEdit: pendingEdit.current,
    });
    if (!next) return;
    editToken.current = next.token;
    beforeEdit.current = next.savedDraft;
    pendingEdit.current = next.pendingEdit ?? [];
    editingActive.current = next.editing;
    draft.set(next.current);
    files.keep(next.current);
    persistNow(next.current, true);
  }, [draft, files, persistNow]);
  useEffect(() => {
    if (!keep) return;
    const save = (edit = false) => {
      if (editingActive.current) return;
      persistNow(draft.get(), edit);
    };
    const unsubscribe = draft.subscribe(() => save(true));
    return () => {
      unsubscribe();
      persistNow(
        draftValueToPersist(editingActive.current, draft.get(), beforeEdit.current),
        false,
      );
    };
  }, [keep, draft, persistNow]);
  // A file uploaded meanwhile is kept with it, by its blob.
  useEffect(() => {
    if (keep && !editingActive.current) {
      keepDraft(keep, { value: draft.get(), uploads: files.uploads }, generation.current!);
    }
  }, [keep, draft, files.uploads]);
  // Each message waits for the one before to be accepted, so that the
  // Node queues them in the order they were sent.
  const sending = useRef<Promise<unknown>>(Promise.resolve());
  return {
    draft,
    setDraft: draft.set,
    failure,
    setFailure,
    files,
    sending,
    machine,
    beforeEdit,
    pendingEdit,
    editToken,
    editingActive,
    releaseEdit,
  };
}

type Draft = ReturnType<typeof newDraft>;

function newDraft(initial: ComposerValue = []) {
  let value: ComposerValue = initial;
  const listeners = new Set<() => void>();
  return {
    get: () => value,
    set(next: ComposerValue | ((current: ComposerValue) => ComposerValue)) {
      const v = typeof next === "function" ? next(value) : next;
      if (v === value) return;
      value = v;
      for (const l of listeners) l();
    },
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
}

function useDraft(d: Draft) {
  return useSyncExternalStore(d.subscribe, d.get);
}

type SessionComposerProps = Parameters<typeof SessionComposerBox>[0];

// SessionComposer is the message box of a session, or of one about to
// start. The message stays in it until the Node accepts it. Boxes given
// one state edit one draft.
// Without state, a box of its own keeps its draft by keep, if given.
export function SessionComposer({
  state,
  keep,
  ...props
}: Omit<SessionComposerProps, "state"> & { state?: ComposerState; keep?: string }) {
  return state ? (
    <SessionComposerBox {...props} state={state} />
  ) : (
    <OwnSessionComposer key={keep} {...props} {...(keep ? { keep } : {})} />
  );
}

function OwnSessionComposer({
  keep,
  ...props
}: Omit<SessionComposerProps, "state"> & { keep?: string }) {
  const state = useComposerState(props.upload, props.uploadScope, "", keep);
  return <SessionComposerBox {...props} state={state} />;
}

function SessionComposerBox({
  state,
  ref,
  focusOnOpen = false,
  status,
  canSend,
  onSend,
  onSendFiles,
  onStop,
  above,
  context,
  tools,
  addMenu,
  suggestions,
  notice,
  upload,
  request,
  requestStatus,
  aside = false,
  onAsideChange,
  inlineFiles = false,
  voice,
  editing,
  history,
}: {
  state: ComposerState;
  ref?: Ref<SessionComposerHandle>;
  focusOnOpen?: boolean;
  status: ComposerStatus;
  // canSend says whether text, with files files, can be sent.
  canSend: (text: string, files: number) => boolean;
  // steer gives this message to the running turn, which takes it between its
  // steps, rather than queueing it.
  onSend: (text: string, attachments: SentFile[], steer: boolean) => Promise<CommandOutcome>;
  // onSendFiles, where given, sends in onSend's place, and takes files yet
  // to be uploaded with the message rather than waiting for them.
  onSendFiles?: (text: string, files: MessageFile[], steer: boolean) => Promise<CommandOutcome>;
  // upload gives the Node a file to send; without it no files are taken.
  upload?: Uploader;
  // Uploaded blobs belong to one Node; local files transfer when it changes.
  uploadScope?: string;
  onStop?: () => void;
  // above sits over the box, outside it: e.g. a new conversation's choices.
  above?: ReactNode;
  // context is the row above the text, e.g. a ComposerContext.
  context?: ReactNode;
  // tools go in the bar below the text, before the send button.
  tools?: ReactNode;
  // addMenu adds session choices to the existing + menu and phone sheet.
  addMenu?: ReactNode;
  // suggestions open from the text as it is typed, e.g. ComposerSuggestions.
  suggestions?: ReactNode;
  // notice says something about the session above the box, e.g. that a
  // change could not be put in force.
  notice?: string;
  // request is what the agent waits for, shown in the composer's place;
  // requestStatus says it over it.
  request?: ReactNode;
  requestStatus?: string;
  // aside says the reader has set the request aside to chat; without
  // onAsideChange it cannot be.
  aside?: boolean;
  onAsideChange?: (aside: boolean) => void;
  // inlineFiles says the agent is given files where they sit in the text,
  // so they are put there.
  inlineFiles?: boolean;
  // voice is the Node words are dictated to, where it has an engine.
  voice?: Remote;
  // editing, given, says a sent or queued message is being edited, put in the
  // box by edit; onCancel is told when the edit is let go. With onSave, submit
  // updates the queued message in place rather than sending a new one.
  editing?: {
    mode?: "sent" | "queued";
    onCancel: () => void;
    onSave?: (text: string) => Promise<CommandOutcome>;
  };
  history?: readonly string[];
}) {
  const {
    setDraft,
    failure,
    setFailure,
    files,
    sending,
    machine,
    beforeEdit,
    pendingEdit,
    editToken,
    editingActive,
  } = state;
  const error =
    failure &&
    (failure.code === uncertainCode
      ? t("draft.uncertain")
      : (uploadFailure(failure, machine) ?? t("command.rejected", { message: failure.message })));
  const draft = useDraft(state.draft);
  const historyValues = useMemo(() => history?.map((text): ComposerValue => [text]), [history]);
  const enterSends = useEnterSends();
  // The directory of a new conversation being picked to mention.
  const [starting, setStarting] = useState<string>();
  const actions = useRef<ComposerActions>(null);
  const covered = useContext(ComposerFocusCovered);
  const focusOnMount = useEffectEvent(() => {
    if (focusOnOpen && desktopWindow() && !covered && (!request || aside)) actions.current?.focus();
  });
  // A keyed conversation opens once. Closing an overlay has its own focus restoration.
  useEffect(() => {
    focusOnMount();
  }, []);
  useImperativeHandle(ref, () => ({
    edit(text, attachments) {
      editToken.current++;
      pendingEdit.current = [];
      const wasEditing = editingActive.current;
      editingActive.current = true;
      setDraft((current) => {
        if (!wasEditing) beforeEdit.current = current;
        return placeFiles(text, attachments, files.load(attachments));
      });
      actions.current?.focus();
    },
    cancelEdit() {
      editToken.current++;
      const restored = beforeEdit.current;
      beforeEdit.current = [];
      pendingEdit.current = [];
      editingActive.current = false;
      setDraft(restored);
      files.keep(restored);
    },
    load(text, attachments, waiting = []) {
      const value: ComposerValue = [
        ...placeFiles(text, attachments, files.load(attachments)),
        ...(waiting.length
          ? files.add(waiting.map(({ name, data }) => new File([data], name, { type: data.type })))
          : []),
      ];
      if (editingActive.current && editing?.mode === "queued") {
        beforeEdit.current = appendDraft(beforeEdit.current, value);
        return;
      }
      setDraft((current) => appendDraft(current, value));
    },
  }));
  const sendable = (message: ComposerValue) =>
    onSendFiles
      ? queueable(message, files.uploads) && canSend(said(message), chips(message).length)
      : ready(message, files.uploads) &&
        canSend(said(message), attachmentsOf(message, files.uploads).length);
  const empty = (message: ComposerValue) =>
    said(message).trim() === "" && chips(message).length === 0;
  const errorId = useId();
  const dictates = useVoice(voice) !== undefined;
  const submit = (
    message: ComposerValue,
    _: unknown,
    options: { followUp: ComposerFollowUp; talk: boolean },
  ) => {
    if (!sendable(message)) return;
    const sent = said(message);
    if (editing?.onSave) {
      const previous = beforeEdit.current;
      const onSave = editing.onSave;
      const token = editToken.current;
      pendingEdit.current = options.talk ? [] : message;
      if (!options.talk) setDraft([]);
      const answer = onSave(sent);
      sending.current = sending.current.then(async () => {
        const out = await answer;
        const stillCurrent = editToken.current === token;
        if (stillCurrent) {
          pendingEdit.current = [];
          if (out.accepted) {
            beforeEdit.current = [];
            editingActive.current = false;
          }
        }
        setDraft((current) => {
          const next = settleEditSave(stillCurrent, current, message, previous, out.accepted);
          if (stillCurrent && out.accepted) files.keep(next);
          return next;
        });
        if (stillCurrent) setFailure(out.accepted ? undefined : out);
      });
      return;
    }
    const attachments = attachmentsOf(message, files.uploads);
    // Sending is when the reader may want to hear back.
    askToNotify();
    // Words talked are sent alone; the draft stays in the box.
    if (!options.talk) {
      beforeEdit.current = [];
      editingActive.current = false;
      setDraft([]);
    }
    const taken = files.take(message);
    // Handed over at once, so that it is kept even before those sent ahead
    // of it are answered; their answers are heard in order.
    const steer = options.followUp === "steer";
    const answer = onSendFiles
      ? onSendFiles(sent, messageFiles(message, files.uploads), steer)
      : onSend(sent, attachments, steer);
    sending.current = sending.current.then(async () => {
      const out = await answer;
      // A failed message is kept, shown with those unsent to send again.
      if (!out.accepted && (out.code === "withdrawn" || out.code === failedCode)) return;
      if (!out.accepted) {
        setDraft((current) => appendDraft(message, current));
        files.restore(taken);
        setFailure(out);
      } else {
        files.release(taken);
        setFailure(undefined);
      }
    });
  };
  if (useMasking()) return <>***</>;
  return (
    <div className="grid grid-cols-1 gap-2">
      {error && <PrivateError id={errorId}>{error}</PrivateError>}
      {notice && <PrivateError>{notice}</PrivateError>}
      {above}
      <ComposerTakeover
        request={
          request && (
            // Leave room for the shell, takeover bar and dock outside the scroll area.
            <div className="min-h-0 max-h-(--request-height) overflow-y-auto overscroll-contain [--request-height:calc(100dvh_-_--spacing(32)_-_env(safe-area-inset-top)_-_env(safe-area-inset-bottom))]">
              {request}
            </div>
          )
        }
        status={requestStatus}
        {...(onStop ? { onStop } : {})}
        {...(onAsideChange ? { aside, onAsideChange } : {})}
        labels={
          {
            stop: t("session.stop"),
            setAside: t("request.setAside"),
            resume: t("request.resume"),
            held: t("request.held"),
          } satisfies ComposerTakeoverLabels
        }
      >
        <Composer
          value={draft}
          onValueChange={(v) => {
            setDraft(v);
            files.keep(uploadsToKeep(v, beforeEdit.current));
          }}
          {...(!editing && historyValues ? { history: historyValues } : {})}
          onSubmit={submit}
          {...(editing
            ? {
                editing: editing.mode === "queued" ? ("queued" as const) : true,
                onCancelEdit: () => {
                  editToken.current++;
                  const restored = beforeEdit.current;
                  beforeEdit.current = [];
                  editingActive.current = false;
                  setDraft(restored);
                  files.keep(restored);
                  editing.onCancel();
                },
              }
            : {})}
          {...(onStop ? { onStop } : {})}
          status={status}
          followUp="queue"
          popups="trigger"
          submitOnEnter={enterSends}
          actionsRef={actions}
          // A command keeps the composer's own look.
          renderMention={(m) =>
            m.trigger === "@" ? <MentionLook id={m.id} label={m.label} chip /> : undefined
          }
          // An empty box the composer knows itself; this says the
          // message can't go, e.g. the queue is full or files still upload.
          submitDisabled={!empty(draft) && !sendable(draft)}
          {...(upload && editing?.mode !== "queued"
            ? { onAddFiles: (accepted: File[]) => files.add(accepted) }
            : {})}
          attachmentState={(a) => {
            const u = files.uploads.get(a.id);
            return u?.state === "uploading"
              ? { progress: u.progress ?? null }
              : u?.error
                ? { error: privateText(u.error) }
                : undefined;
          }}
          labels={
            {
              submit: t("session.send"),
              queue: t("composer.queue"),
              steer: t("composer.steer"),
              followUpHint: (mode, modifier) =>
                t(mode === "queue" ? "composer.queueHint" : "composer.steerHint", { modifier }),
              more: (n) => (n === 1 ? t("files.moreOne") : t("files.more", { n })),
              stop: t("session.stop"),
              attach: t("files.attach"),
              quote: t("composer.quote"),
              upload: t("composer.upload"),
              draft: t("composer.draft"),
              write: t("composer.write"),
              preview: t("composer.preview"),
              pasteAs: t("composer.pasteAs"),
              pastePlain: t("composer.pastePlain"),
              showAsUrl: t("composer.showAsUrl"),
              fetched: (time) => t("composer.fetched", { time }),
              removeItem: (name) => t("composer.removeItem", { name }),
              retryItem: (name) => t("composer.retryItem", { name }),
              selected: (chip) => t("composer.selected", { chip }),
              drop: t("composer.drop"),
              secret: t("composer.secret"),
              secretDetail: t("composer.secretDetail"),
              keepSecret: t("composer.keepSecret"),
              saveSecret: (name) => t("composer.saveSecret", { variable: `$${name}` }),
              history: (position, count) => t("composer.history", { position, count }),
              add: t("agents.addButton"),
              tools: t("composer.options"),
              expand: t("preview.expand"),
              collapse: t("preview.collapse"),
              pasteLink: t("share.link"),
              pastePreview: t("composer.preview"),
              open: t("guest.open"),
              retry: t("voice.retry"),
              remove: t("queue.remove"),
              update: t("dialog.save"),
              updateQueued: t("link.update"),
              cancel: t("dialog.cancel"),
              uploading: (percent) =>
                percent ? t("composer.uploadProgress", { percent }) : t("composer.uploading"),
              words: (n) => (n === 1 ? t("message.word") : t("message.words", { n })),
              editing: t("message.editing"),
              editingDetail: t("message.editingDetail"),
            } satisfies Partial<ComposerLabels>
          }
        >
          {context}
          {/* An agent given a message's files apart from its text has
              them in a row of their own. */}
          <ComposerAttachments placement={inlineFiles ? "inline" : "row"} />
          <ComposerEditor
            lang={contentLang}
            previewProps={markdownProps()}
            aria-label={t("session.placeholder")}
            placeholder={t("session.placeholder")}
            {...(error ? { "aria-invalid": true, "aria-describedby": errorId } : {})}
          />
          <StartOpener value={(cwd) => setStarting(cwd)}>{suggestions}</StartOpener>
          <ComposerToolbar>
            <ComposerAttach data-input-group-fold="">
              {addMenu && (
                <>
                  <ComposerAttachFiles />
                  {addMenu}
                </>
              )}
            </ComposerAttach>
            {starting !== undefined && (
              <StartPicker
                cwd={starting}
                open
                onOpenChange={(open) => !open && setStarting(undefined)}
                onPick={(mention) => actions.current?.insert([mention, " "])}
              />
            )}
            {tools}
            <ComposerHistoryHint />
            {voice && dictates && <ComposerDictation client={voice} className="ms-auto" />}
            <ComposerSubmit className={dictates ? undefined : "ms-auto"} />
          </ComposerToolbar>
        </Composer>
      </ComposerTakeover>
    </div>
  );
}

export const appendDraft = (draft: ComposerValue, value: ComposerValue): ComposerValue => [
  ...draft,
  ...(draft.length && value.length ? ["\n\n"] : []),
  ...value,
];

// restoreDraftAfterEdit returns the draft set aside before editing, preserving
// any text typed while the edit was saving alongside the pre-edit draft.
export const restoreDraftAfterEdit = (
  current: ComposerValue,
  previous: ComposerValue,
): ComposerValue => appendDraft(previous, current);

// uploadsToKeep retains uploads referenced by either the active composer value
// or the pre-edit draft set aside while editing another message.
export const uploadsToKeep = (current: ComposerValue, savedDraft: ComposerValue): ComposerValue =>
  savedDraft.length ? [...current, ...savedDraft] : current;

// draftValueToPersist keeps the pre-edit draft in storage while editing a sent
// or queued message so switching sessions never overwrites it with the edited text.
export const draftValueToPersist = (
  editing: boolean,
  current: ComposerValue,
  savedDraft: ComposerValue,
): ComposerValue => (editing ? savedDraft : current);

export type ComposerEditSnapshot = {
  editing: boolean;
  token: number;
  current: ComposerValue;
  savedDraft: ComposerValue;
  pendingEdit?: ComposerValue;
};

// releaseEditTransition converts an active queued edit into a normal draft
// when the queued message leaves the queue: it clears edit mode, preserves
// any set-aside draft (with its attachments), any submitted edit still saving,
// and the visible text, and bumps the edit token so any in-flight save
// completion becomes a no-op.
export function releaseEditTransition(
  state: ComposerEditSnapshot,
): ComposerEditSnapshot | undefined {
  if (!state.editing) return undefined;
  return {
    editing: false,
    token: state.token + 1,
    current: appendDraft(appendDraft(state.savedDraft, state.pendingEdit ?? []), state.current),
    savedDraft: [],
    pendingEdit: [],
  };
}

// settleEditSave decides the next composer draft when a queued edit save
// settles; stale responses from a superseded edit never overwrite the active
// composer content.
export function settleEditSave(
  stillCurrent: boolean,
  current: ComposerValue,
  submitted: ComposerValue,
  previous: ComposerValue,
  accepted: boolean,
): ComposerValue {
  if (!stillCurrent) return current;
  return accepted ? restoreDraftAfterEdit(current, previous) : appendDraft(submitted, current);
}

const noUpload = () => Promise.reject(new Error("no uploads"));
