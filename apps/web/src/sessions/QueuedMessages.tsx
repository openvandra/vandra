import { ArrowShrink02Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { Failure, type Remote } from "@openvandra/keywire/state";
import {
  API,
  type AppCommands,
  command,
  decodeUnqueueResult,
  type Guest,
  type QueuedMessage,
  type SentFile,
  type Session,
  SessionState,
} from "@vandra/app";
import { useState } from "react";
import { ComposerQueue, type ComposerQueueLabels } from "@/components/composer-queue";
import { Button } from "@/components/ui/button";
import { t } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import { agentIcon } from "./agentIcon.tsx";
import { compactText } from "./compact.ts";
import { useImageSources } from "./images.tsx";
import { MessagePartyTitle } from "./MessageParties.tsx";
import { messageEnvelope } from "./messageEnvelope.ts";
import { queuedImages, queueThumbs } from "./queuedAttachments.ts";
import { queuedRefs } from "./queuedRefs.ts";
import { canSendOriginal, needsOriginalChoice } from "./translation.ts";

// QueuedMessages shows what was sent during a turn and waits for it to end,
// to edit in place or back in the composer, reorder, drop, or send now:
// into the running turn, with canSteer, or as the next turn once nothing
// runs. A turn that did not complete leaves the queue waiting for the user.
export function QueuedMessages({
  client,
  session,
  queue,
  commands,
  onLoad,
  own,
  canReorder = true,
  canSteer = true,
  agentSupportsSteer = true,
  agentName,
  waitingFor,
}: {
  client: Remote;
  own?: (guest: Guest | undefined) => boolean;
  canReorder?: boolean;
  canSteer?: boolean;
  agentSupportsSteer?: boolean;
  agentName?: string | undefined;
  // waitingFor says why the queue waits while the session is idle, where
  // it is not that the last turn did not complete.
  waitingFor?: string;
  session: Session;
  queue: QueuedMessage[];
  commands: AppCommands;
  onLoad: (text: string, attachments: SentFile[]) => void;
}) {
  const [error, setError] = useState("");
  const srcs = useImageSources(queuedImages(queue.flatMap((q) => q.attachments)));
  if (queue.length === 0) return null;
  const idle = session.state === SessionState.IDLE;
  const sendOriginal = async (entry: QueuedMessage) => {
    if (!entry.translation || !canSendOriginal(entry, own)) return;
    try {
      await command(client, API.queueRemove, {
        sessionId: session.id,
        id: entry.id,
        run: true,
        originalAttempt: entry.translation.attempt,
      });
      setError("");
    } catch (error) {
      setError(t(error instanceof Failure ? "translation.rejected" : "translation.unknown"));
    }
  };
  const act = async (id: string, run: boolean) => {
    if (run && queue.some((q) => String(q.id) === id && needsOriginalChoice(q))) {
      setError(t("translation.originalChoice"));
      return;
    }
    const out = await commands.unqueue(session.id, BigInt(id), run);
    if (out.accepted && out.result) {
      const result = decodeUnqueueResult(out.result);
      if (result.deferred) {
        setError(t("queue.deferred", { position: result.position }));
        return;
      }
    }
    setError(out.accepted ? "" : t("command.rejected", { message: out.message }));
  };
  const save = async (id: string, text: string) => {
    // The row showed its mentions by name: the edit gets their tags back.
    const was = queue.find((q) => String(q.id) === id)?.text ?? "";
    const out = await commands.editQueued(session.id, BigInt(id), queuedRefs(was).restore(text));
    setError(out.accepted ? "" : t("command.rejected", { message: out.message }));
  };
  const edit = async (id: string) => {
    const message = queue.find((q) => String(q.id) === id);
    if (!message) return;
    const out = await unqueueForEdit(commands, session.id, message, onLoad);
    setError(out.accepted ? "" : t("command.rejected", { message: out.message }));
  };
  const reorder = async (ids: string[]) => {
    const out = await commands.reorderQueue(session.id, ids.map(BigInt));
    if (out.accepted && out.result) {
      const result = decodeUnqueueResult(out.result);
      if (result.deferred) {
        setError(t("queue.deferred", { position: result.position }));
        return;
      }
    }
    setError(out.accepted ? "" : t("command.rejected", { message: out.message }));
  };
  return (
    <div className="grid grid-cols-1 gap-2">
      {error && <PrivateError>{error}</PrivateError>}
      {queue.map(
        (entry, index) =>
          entry.translation &&
          canSendOriginal(entry, own) &&
          (idle || canSteer) && (
            <div className="flex items-center gap-2 text-sm" key={entry.translation.attempt}>
              <span role="status">{t("translation.unsentAt", { position: index + 1 })}</span>
              <Button
                type="button"
                size="xs"
                variant="outline"
                onClick={() => void sendOriginal(entry)}
              >
                {t("translation.sendOriginal")}
              </Button>
            </div>
          ),
      )}
      {!idle && !agentSupportsSteer && (
        <p className="px-2 text-muted-foreground text-xs">
          {noSteerMessage(agentName || session.agent)}
        </p>
      )}
      <ComposerQueue
        items={queue.map((q) => ({
          id: String(q.id),
          ...(q.command?.kind.case === "compact"
            ? {
                text: t("queue.compact"),
                icon: <HugeiconsIcon icon={ArrowShrink02Icon} strokeWidth={2} />,
                editable: false,
              }
            : q.watch
              ? { text: q.watch.name, editable: false }
              : queuedText(q.text)),
          ...(q.translation
            ? {
                editable: false,
                from: (
                  <Button
                    type="button"
                    size="xs"
                    variant="ghost"
                    className="max-w-full"
                    title={t("queue.moveToComposer")}
                    onClick={() => void edit(String(q.id))}
                  >
                    <span className="truncate">{t("queue.moveToComposer")}</span>
                  </Button>
                ),
              }
            : {}),
          ...(q.guest
            ? { time: `${q.guest.name}${q.guest.anonymous ? ` · ${t("guest.anonymous")}` : ""}` }
            : {}),
          attachments: queueThumbs(q.attachments, srcs),
        }))}
        paused={idle}
        {...(idle ? { pausedReason: waitingFor ?? t("queue.waiting") } : {})}
        {...(idle || canSteer ? { onSendNow: (id: string) => void act(id, true) } : {})}
        onRemove={(ids) => {
          for (const id of ids) void act(id, false);
        }}
        onEdit={(id) => void edit(id)}
        onSaveEdit={(id, text) => void save(id, text)}
        {...(canReorder ? { onReorder: (ids: string[]) => void reorder(ids) } : {})}
        labels={queueLabels()}
      />
    </div>
  );
}

// queuedText is a queued message as its row shows it: one another session
// sent, by what it says after its sender, as a received message names it,
// not its envelope, which is the Node's to write and is not edited. The
// sender is cut short, so that what it says keeps the row.
function queuedText(text: string) {
  const envelope = messageEnvelope(text);
  if (!envelope) return { text: queuedRefs(text).shown };
  return {
    text: queuedRefs(envelope.body).shown,
    icon: agentIcon(envelope.from.agent ?? ""),
    from: <MessagePartyTitle party={envelope.from} />,
    editable: false,
  };
}

// unqueueForEdit puts a queued message back in the composer, only once the
// Node has taken it out of the queue.
export async function unqueueForEdit(
  commands: Pick<AppCommands, "unqueue">,
  sessionId: string,
  message: QueuedMessage,
  load: (text: string, attachments: SentFile[]) => void,
) {
  const out = await commands.unqueue(sessionId, message.id, false);
  if (out.accepted) {
    load(
      message.command?.kind.case === "compact" ? compactText : message.text,
      message.attachments,
    );
  }
  return out;
}

// queueLabels are a queue's words.
export const queueLabels = (): ComposerQueueLabels => ({
  queued: (n) => t("queue.queued", { n }),
  paused: t("queue.paused"),
  more: (n) => t("queue.more", { n }),
  less: t("queue.less"),
  cancel: t("dialog.cancel"),
  save: t("dialog.save"),
  manage: t("queue.manage"),
  move: (position) => t("queue.move", { position }),
  edit: t("queue.edit"),
  sendNow: t("queue.sendNow"),
  sendNext: t("queue.sendNext"),
  remove: t("queue.remove"),
  moveToTop: t("queue.moveToTop"),
  moveToBottom: t("queue.moveToBottom"),
  justQueued: t("queue.justQueued"),
  files: (n) => (n === 1 ? t("queue.file") : t("queue.files", { n })),
  images: (n) => (n === 1 ? t("queue.image") : t("queue.images", { n })),
  announceQueued: (text) => t("queue.announceQueued", { text }),
  announceMoved: (position, n) => t("queue.announceMoved", { position, n }),
  announceRemoved: (n) =>
    n === 1 ? t("queue.announceRemovedOne") : t("queue.announceRemoved", { n }),
  title: t("queue.title"),
  messages: (n) => (n === 1 ? t("queue.message") : t("queue.messages", { n })),
  filter: t("queue.filter"),
  selected: (n) => t("queue.selected", { n }),
  clearSelection: t("queue.clearSelection"),
  select: (position) => t("queue.select", { position }),
  shown: (shown, n) => t("queue.shown", { shown, n }),
  empty: t("queue.empty"),
  close: t("queue.close"),
  keys: {
    move: t("queue.keys.move"),
    reorder: t("queue.keys.reorder"),
    select: t("queue.keys.select"),
    edit: t("queue.keys.edit"),
    remove: t("queue.keys.remove"),
    sendNow: t("queue.keys.sendNow"),
  },
  queuedDetail: null,
  editing: (position) => t("queue.editing", { position }),
  editingDetail: t("queue.editingDetail"),
  clear: t("queue.clear"),
  clearAll: t("queue.clearAll"),
  pause: t("queue.pause"),
  resume: t("queue.resume"),
  sending: t("queue.sending"),
});

// noSteerMessage explains why mid-turn steering is unavailable, using a
// generic subject when the agent name is absent (such as MESSAGE/APPROVE
// guest views that omit manager-only session metadata).
export function noSteerMessage(agent: string): string {
  const name = agent.trim();
  return name ? t("queue.noSteer", { agent: name }) : t("queue.noSteerGeneric");
}
