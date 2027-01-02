import { Button, type ComposerPart, ComposerQueue, MessageError } from "agentui/native";
import { cleanup, computed, signal, View } from "nsh";
import { attachmentDownloads } from "./attachment-downloads.ts";
import {
  GUEST_FILES,
  guestBlobPrefix,
  hasGuestAuthorizedBlob,
  hasGuestStructuredImage,
} from "./client/files.ts";
import type { NativeGuest } from "./client/guest.ts";
import { ComposerFiles } from "./composer-files.ts";
import { sameHistory, sentMessageHistory } from "./composer-history.ts";
import { sentComposerMessage } from "./composer-suggestions.ts";
import { fileSuggestions } from "./file-suggestions.ts";
import { GuestManagement } from "./GuestManagement.tsx";
import { type FileInput, fileError, pickComposerFiles } from "./pick-composer-files.ts";
import { enterSends, followUpBehavior } from "./preferences.ts";
import { queueMessage } from "./queue-message.ts";
import { isQueuedImageAttachment } from "./queue-thumbnails.ts";
import { guestActions, guestSession, ownsGuest } from "./shared/guestModel.ts";
import { catalogModelName } from "./views/agentModels.ts";
import { GuestConversation } from "./views/GuestConversation.tsx";
import { NewConversationComposer } from "./views/NewConversationComposer.tsx";
import { guardTranscriptImageOpen, OpenTranscriptImage } from "./views/OpenTranscriptImage.ts";
import { PermissionView } from "./views/PermissionView.tsx";
import { QuestionsView } from "./views/QuestionsView.tsx";
import { queueSender } from "./views/QueueSender.tsx";
import type { ShownFile } from "./views/shownFiles.ts";
import { previewSource } from "./views/transcriptMedia.ts";

export function Guest(props: { guest: NativeGuest; onBack: () => void }) {
  const guest = props.guest;
  const guestScope = `guest:${guest.id}`;
  const openImage = OpenTranscriptImage();
  let disposed = false;
  const closeGuestMedia = () => {
    openImage?.(undefined, { scope: guestScope });
    attachmentDownloads.clearScope(guestScope);
  };
  cleanup(guest.watchImages(closeGuestMedia));
  const revision = signal(0);
  const held = () => {
    revision();
    return guest;
  };
  const renderSender = queueSender(() => held().view?.queued ?? []);
  const previews = computed(() => held().media);
  const suggestions = fileSuggestions(
    (text) => guest.findFiles(text),
    () => !!held().view && held().connected && guestActions(held().view!.level).manage,
  );
  const value = signal<ComposerPart[]>([]);
  const removeQueued = async (ids: string[]) => {
    for (const id of ids) await guest.unqueue(BigInt(id));
  };
  const files = new ComposerFiles(GUEST_FILES);
  const picking = signal(false);
  const unattached = signal("");
  let draftVersion = 0;
  cleanup(() => {
    disposed = true;
    closeGuestMedia();
    files.clear();
  });
  const clearDraft = () => {
    unattached.set("");
    draftVersion++;
    files.clear();
    value.set([]);
  };
  const attachDisabled = () => picking() || held().restoringQueue;
  const pick = async (images: FileInput) => {
    if (attachDisabled()) return;
    picking.set(true);
    error.set("");
    unattached.set("");
    try {
      const queued = value().filter((part) => part.attachment?.id.startsWith("queue-file-"));
      const limits = { ...GUEST_FILES, files: GUEST_FILES.files - queued.length };
      const picked = await pickComposerFiles(images, limits, files.held().values());
      if (disposed) return;
      if (picked.files.length) {
        draftVersion++;
        value.set(files.add(value(), picked.files));
      }
      unattached.set(picked.error);
    } catch (cause) {
      if (!disposed) unattached.set(fileError(cause));
    } finally {
      picking.set(false);
    }
  };
  const error = signal("");
  const act = (work: Promise<unknown>) => {
    error.set("");
    void work.catch((cause) => {
      if (!disposed) error.set(String(cause));
    });
  };
  const guestActive = () => !disposed && guest.connection.snapshot().state !== "ended";
  const openGuestImage = guardTranscriptImageOpen(openImage, {
    scope: guestScope,
    isActive: guestActive,
    canOpenBlob: (blob) =>
      hasGuestStructuredImage(
        guest.items,
        Object.values(guest.transcript.attachments(guest.turns)).flat(),
        guest.id,
        blob,
      ),
  });
  const canDownloadGuestBlob = (blob: string) =>
    guestActive() &&
    hasGuestAuthorizedBlob(
      guest.items,
      Object.values(guest.transcript.attachments(guest.turns)).flat(),
      guest.id,
      blob,
    );
  const download = (file: ShownFile) => {
    if (!canDownloadGuestBlob(file.blob)) return;
    void attachmentDownloads.start({
      scope: guestScope,
      blob: file.blob,
      isCurrent: () => canDownloadGuestBlob(file.blob),
      read: (signal) => guest.download(file.blob, signal),
    });
  };
  const loadQueueDraft = () => {
    const draft = guest.takeQueueDraft();
    if (!draft) return;
    draftVersion++;
    value.set([
      { text: draft.text },
      ...draft.attachments.map((file, index) => ({
        attachment: { id: `queue-file-${index}`, name: file.name },
      })),
    ]);
  };
  // A late acceptance can arrive without another check, even while this page
  // is away. Consume it before unlocking the empty editor.
  let wasEnded = guest.connection.snapshot().state === "ended";
  cleanup(
    guest.watch(() => {
      const ended = guest.connection.snapshot().state === "ended";
      if (ended && !wasEnded) closeGuestMedia();
      wasEnded = ended;
      loadQueueDraft();
      revision.set(revision() + 1);
    }),
  );
  const editBack = async (id: string) => {
    if (picking()) throw new Error("Finish selecting files before editing a queued message.");
    if (value().length)
      throw new Error("Send or clear the current draft before editing a queued message.");
    await guest.editBack(BigInt(id));
  };
  const sendState = () => held().state.get("send");
  const composerHistory = computed((previous: readonly string[] | undefined) => {
    const current = held();
    const next = sentMessageHistory({
      session: current.view ? guestSession(current.view, guest.shared.grant!) : undefined,
      items: current.items,
      liveIds: current.transcript.liveIds(current.live),
      turnRecords: current.turns,
      turnsReady: current.turnsReady,
      itemOffsets: current.transcript.offsets,
      transcriptBase: current.transcript.base,
      transcriptEpoch: current.transcript.epoch,
      ownsGuest: (sender) =>
        ownsGuest(
          sender,
          guest.shared.id,
          guest.identity.network,
          guest.identity.keypair.publicKey,
        ),
    });
    return sameHistory(previous, next) ? previous! : next;
  });
  return (
    <OpenTranscriptImage.Provider value={openGuestImage}>
      <View class="flex-1 min-h-0">
        <Button variant="ghost" onPress={props.onBack}>
          Back to sharing
        </Button>
        <GuestConversation
          title={held().view?.title || guest.shared.grant!.title}
          sharer={held().view?.sharer || guest.shared.grant!.sharer}
          level={held().view?.level ?? guest.shared.grant!.level}
          expiresMs={held().view?.expiresMs ?? guest.shared.grant!.expiresMs}
          state={
            held().connection.snapshot().state === "ended"
              ? "ended"
              : held().connected
                ? "connected"
                : held().view
                  ? "offline"
                  : "connecting"
          }
          error={error() || held().error}
          session={{
            session: held().view ? guestSession(held().view!, guest.shared.grant!) : undefined,
            sessionKey: guestScope,
            items: held().items,
            attachments: held().transcript.attachments(held().turns),
            media: (blob) => previewSource(held().media?.states[blob]),
            mediaRevision: () => previews(),
            modelName: (id) => catalogModelName(held().view?.agent, id),
            onNearMedia: (blobs, watcher, visible, recover) =>
              previews()?.near(blobs, watcher, visible, recover),
            onLoadMedia: (blob) => {
              if (!guestActive() || !blob.startsWith(guestBlobPrefix(guest.id))) return;
              const media = guest.media;
              void media?.load(blob).catch(() => media.unavailable(blob));
            },
            onDownloadFile: download,
            canDownloadFile: (file) => canDownloadGuestBlob(file.blob),
            downloadState: (blob) => attachmentDownloads.state(guestScope, blob),
            downloadBusy: () => attachmentDownloads.busy(),
            onClearDownloadError: (blob) => attachmentDownloads.clearError(guestScope, blob),
            requests: held().requests,
            turnRecords: held().turns,
            turnsReady: held().turnsReady,
            itemOffsets: held().transcript.offsets,
            transcriptBase: held().transcript.base,
            transcriptEpoch: held().transcript.epoch,
            transcriptRevision: held().transcript.revision,
            liveIds: held().transcript.liveIds(held().live),
            catchingUp: held().syncing,
            running: !!held().view?.running,
            connected: held().connected,
            moreHistory: held().transcript.more,
            loadingHistory: held().transcript.loading,
            historyLimited: held().transcript.limited,
            onLoadEarlier: () => guest.earlier(),
          }}
          requestCount={
            held().asks.length +
            [...held().state].filter(
              ([key, command]) => key !== "send" && command.phase === "uncertain",
            ).length
          }
          request={
            <>
              <Each
                of={[...held().state].filter(
                  ([key, command]) => key !== "send" && command.phase === "uncertain",
                )}
                key={([key]) => key}
              >
                {(entry) => (
                  <Button onPress={() => act(guest.check(entry()[0]))}>
                    Check unknown outcome
                  </Button>
                )}
              </Each>
              <Each
                of={held().asks.filter((request) => request.kind.case === "questions")}
                key={(request) => request.id}
              >
                {(request) => (
                  <QuestionsView
                    request={request()}
                    connected={held().connected}
                    pending={held().state.get(request().id)?.phase === "pending"}
                    accepted={held().state.get(request().id)?.phase === "accepted"}
                    uncertain={held().state.get(request().id)?.phase === "uncertain"}
                    error={held().state.get(request().id)?.error ?? ""}
                    onAnswer={(answers) => act(guest.answerQuestions(request().id, answers))}
                  />
                )}
              </Each>
              <Each
                of={held().asks.filter((request) => request.kind.case !== "questions")}
                key={(request) => request.id}
              >
                {(request) => (
                  <PermissionView
                    request={request()}
                    connected={held().connected}
                    pending={held().state.get(request().id)?.phase === "pending"}
                    uncertain={held().state.get(request().id)?.phase === "uncertain"}
                    accepted={held().state.get(request().id)?.phase === "accepted"}
                    error={held().state.get(request().id)?.error ?? ""}
                    onAnswer={(option) => act(guest.answer(request().id, option))}
                  />
                )}
              </Each>
            </>
          }
          composer={
            <If when={held().view && guestActions(held().view!.level).send}>
              <If when={held().uploading}>
                <Button variant="outline" onPress={() => guest.cancelUpload()}>
                  Cancel upload
                </Button>
              </If>
              <If when={sendState()?.phase === "uncertain"}>
                <MessageError
                  title="Message outcome unknown"
                  description="Check the Node's recorded outcome before sending another message."
                />
                <Button onPress={() => act(guest.check("send"))}>Check again</Button>
              </If>
              <If when={held().view?.queued.length}>
                <ComposerQueue
                  renderFrom={renderSender}
                  items={(held().view?.queued ?? []).map((entry) => ({
                    id: String(entry.id),
                    ...queueMessage(entry, true),
                    attachments: entry.attachments.map((file, index) => ({
                      id: String(index),
                      name: file.name,
                      kind: isQueuedImageAttachment(file.name, file.mediaType)
                        ? ("image" as const)
                        : ("file" as const),
                    })),
                  }))}
                  paused={!held().view?.running}
                  pausedReason="Waiting for you"
                  sending={
                    !held().connected ||
                    ["pending", "uncertain"].includes(held().state.get("queue")?.phase ?? "")
                  }
                  edits
                  onEdit={({ id }) => act(editBack(id))}
                  removable
                  onRemove={({ ids }) => act(removeQueued(ids))}
                  sendsNow={!held().view?.running || held().stoppable}
                  onSendNow={
                    !held().view?.running || held().stoppable
                      ? ({ id }) => act(guest.unqueue(BigInt(id), true))
                      : undefined
                  }
                  savesEdits
                  onSaveEdit={({ id, text }) => {
                    const entry = guest.view?.queued.find((entry) => String(entry.id) === id);
                    if (!entry || !queueMessage(entry, true).editable) return;
                    act(guest.editQueued(entry.id, text));
                  }}
                />
              </If>
              <NewConversationComposer
                tools={
                  <If when={held().view?.session && guestActions(held().view!.level).manage}>
                    <GuestManagement
                      guest={guest}
                      phase={held().state.get("manage")?.phase}
                      view={held().view!}
                      blocked={
                        !held().connected ||
                        ["pending", "uncertain"].includes(held().state.get("manage")?.phase ?? "")
                      }
                      onError={error.set}
                    />
                  </If>
                }
                suggestions={
                  held().view && guestActions(held().view!.level).manage ? suggestions.items() : []
                }
                suggestionStatus={suggestions.status()}
                onSuggestionQueryChange={suggestions.query}
                history={composerHistory()}
                value={value()}
                onValueChange={(next) => {
                  draftVersion++;
                  files.sync(next);
                  value.set(next);
                  unattached.set("");
                }}
                error={unattached()}
                onErrorDismiss={() => unattached.set("")}
                disabled={held().restoringQueue}
                attachDisabled={attachDisabled()}
                maxFiles={GUEST_FILES.files}
                onAttach={pick}
                toolItems={[
                  {
                    id: "photos",
                    label: "Photos",
                    onPress: () => void pick(true),
                    disabled: attachDisabled(),
                  },
                ]}
                status={held().view?.running ? "running" : "ready"}
                submitDisabled={
                  picking() ||
                  held().uploading ||
                  !held().connected ||
                  sendState()?.phase === "pending" ||
                  sendState()?.phase === "uncertain"
                }
                enterSends={enterSends()}
                onStop={held().stoppable ? () => act(guest.stop()) : undefined}
                followUps
                followUpMode={followUpBehavior()}
                onSubmit={(message, options) => {
                  const submittedVersion = draftVersion;
                  act(
                    guest.send(
                      sentComposerMessage(message.filter((part) => !part.attachment)),
                      options.followUp === "steer",
                      files.files(
                        message.filter((part) => !part.attachment?.id.startsWith("queue-file-")),
                      ),
                      message.flatMap((part) =>
                        part.attachment?.id.startsWith("queue-file-")
                          ? [Number(part.attachment.id.slice(11))]
                          : [],
                      ),
                      {
                        onAccepted: () => {
                          if (!disposed && draftVersion === submittedVersion) clearDraft();
                        },
                      },
                    ),
                  );
                }}
              />
            </If>
          }
        />
      </View>
    </OpenTranscriptImage.Provider>
  );
}
