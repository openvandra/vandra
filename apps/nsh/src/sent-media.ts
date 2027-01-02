import { create } from "@bufbuild/protobuf";
import {
  type Attachment,
  AttachmentSchema,
  SentMessage_State as Delivery,
  type SentMessage,
} from "@vandra/app";
import { cleanup, computed, signal } from "nsh";
import type { Snapshot } from "./client/client.ts";
import type { Attached } from "./client/files.ts";
import type { LocalSendQueue } from "./local-sends.ts";
import { stripAttachedLines } from "./views/attachedLines.ts";
import type { ImageSource } from "./views/transcriptMedia.ts";
import { promptEnd, turnMatchesEpoch } from "./views/turnPrompts.ts";

const picture = (name: string, type: string) =>
  /^image\/(png|jpeg|webp|gif)$/i.test(type) ||
  ((!type || type === "application/octet-stream") && /\.(png|jpe?g|webp|gif)$/i.test(name));

export function restoredFiles(files: readonly Attachment[] = []) {
  return files.map((file) =>
    !file.image && picture(file.name, file.mediaType)
      ? create(AttachmentSchema, { name: file.name, image: {} })
      : file,
  );
}

// A steer has a receipt for the running turn but no new Turn of its own.
// Pair the extra users inside that turn in delivery order, never by caption.
function followUps(state: Snapshot, receipts: readonly SentMessage[]) {
  const result = new Map<string, string>();
  const targets = new Set(receipts.map((m) => m.turn));
  for (const turn of state.turnRecords) {
    if (
      !targets.has(turn.id) ||
      turn.rewound ||
      turn.dismissed ||
      turn.start < state.transcriptBase ||
      !turnMatchesEpoch(turn, state.transcriptEpoch)
    )
      continue;
    const end = promptEnd(turn, state.turnRecords, state.transcriptEpoch);
    const batch = receipts.filter((m) => m.turn === turn.id);
    let primary = false;
    let index = 0;
    for (const item of state.items) {
      if (item.kind.case !== "user" || item.kind.value.attachedTo) continue;
      const at = state.itemOffsets.get(item.id);
      if (
        at === undefined
          ? turn.outcome || end !== undefined
          : at < turn.start || (end !== undefined && at >= end)
      )
        continue;
      if (!primary && !item.kind.value.steer) {
        primary = true;
        continue;
      }
      const receipt = batch[index++];
      if (receipt?.sender === state.ownKey) result.set(receipt.sentId, item.id);
    }
  }
  return result;
}

// The view owns the URLs. No base64 conversion or disk read on the submit path.
export function sentMedia(queue: LocalSendQueue, snapshot: () => Snapshot) {
  const urls = new Map<Attached, string>();
  const revision = signal(0);
  function release(file: Attached, url: string) {
    if (url.startsWith("blob:")) URL.revokeObjectURL(url);
    urls.delete(file);
  }
  cleanup(() => {
    for (const [file, url] of urls) release(file, url);
  });
  const files = computed(() => {
    revision();
    const state = snapshot();
    const scope = [state.networkId, state.nodeId, state.selected] as const;
    const local = queue.forScope(...scope);
    const recent = queue.recent(...scope);
    const originals = new Map([...recent, ...local].map((entry) => [entry.id, entry]));
    const used = new Set<Attached>();
    const sources: Record<string, ImageSource> = {};
    const previews = new Map<string, Attachment[]>();
    for (const entry of originals.values()) {
      previews.set(
        entry.id,
        entry.files.map((file, index) => {
          if (!picture(file.name, file.type)) return create(AttachmentSchema, { name: file.name });
          const blob = `local:${entry.id}:${index}`;
          used.add(file);
          if (!urls.has(file)) {
            if ("open" in file) {
              urls.set(file, "");
              void file
                .preview?.()
                .then((src) => {
                  if (!urls.has(file)) return;
                  urls.set(file, src);
                  revision.set(revision() + 1);
                })
                .catch(() => {});
            } else urls.set(file, URL.createObjectURL(file));
          }
          const src = urls.get(file);
          if (src) sources[blob] = { src, status: "done" };
          return create(AttachmentSchema, { name: file.name, image: { blob } });
        }),
      );
    }
    for (const [file, url] of urls) if (!used.has(file)) release(file, url);
    return { originals, local, recent, sources, previews };
  });
  return computed(() => {
    const state = snapshot();
    const { originals, local, recent, previews, sources: localSources } = files();
    const sources = { ...localSources };
    const started = new Set<string>();
    const rewound = new Set<string>();
    for (const turn of state.turnRecords) {
      if (!turn.sentId || turn.sender !== state.ownKey) continue;
      if (turn.rewound || turn.dismissed) {
        rewound.add(turn.sentId);
        continue;
      }
      started.add(turn.sentId);
      const attached = previews.get(turn.sentId);
      if (!attached) continue;
      turn.attachments.forEach(({ image }, i) => {
        const localBlob = attached[i]?.image?.blob;
        if (image?.blob && localBlob && sources[localBlob])
          sources[image.blob] = sources[localBlob];
      });
    }
    const entries = (state.queueEntries ?? []).filter(
      (entry) => entry.sender !== state.ownKey || !started.has(entry.sentId),
    );
    const queued = new Set(
      entries.filter((m) => m.sentId && m.sender === state.ownKey).map((m) => m.sentId),
    );
    const sent = state.sent ?? [];
    const mine = new Map(
      sent.filter((m) => m.sender === state.ownKey).map((m) => [m.sentId, m.state]),
    );
    // Unconfirmed attempts have no definite transcript position.
    const steers = sent.filter((m) => m.state === Delivery.STEERED);
    const discarded = new Set<string>();
    for (const m of sent) {
      if (m.sender !== state.ownKey || !m.turn || !originals.has(m.sentId)) continue;
      const turn = state.turnRecords.find((t) => t.id === m.turn);
      if (
        turn &&
        (turn.rewound ||
          turn.dismissed ||
          (!state.catchingUp &&
            turn.startedMs !== 0n &&
            (turn.start < state.transcriptBase || !turnMatchesEpoch(turn, state.transcriptEpoch))))
      )
        discarded.add(m.sentId);
    }
    const extra: Record<string, readonly Attachment[]> = {};
    const recorded = steers.some((m) => originals.has(m.sentId))
      ? followUps(state, steers)
      : new Map<string, string>();
    // The receipts, turn collection and transcript arrive independently.
    // Only the current turn's own STARTED receipt can claim its first live user.
    // The turn receipt can precede the sessions mirror. Consider only the
    // newest start across all senders and never replace another turn's owner.
    const known = state.sessions.find((s) => s.id === state.selected)?.turns ?? 0n;
    let current: SentMessage | undefined;
    let latest = known;
    for (const m of sent) {
      if (m.state !== Delivery.STARTED || !/^[0-9a-f]+$/i.test(m.turn)) continue;
      const n = BigInt(`0x${m.turn}`);
      if (n < latest) continue;
      latest = n;
      current =
        m.sender === state.ownKey && originals.has(m.sentId) && !discarded.has(m.sentId)
          ? m
          : undefined;
    }
    const owner = current && state.turnRecords.find((t) => t.id === current?.turn);
    if (owner && (owner.sender !== state.ownKey || owner.sentId !== current?.sentId))
      current = undefined;
    if (current && !started.has(current.sentId) && !rewound.has(current.sentId)) {
      const original = originals.get(current.sentId);
      const localText = original?.text;
      const live = state.items.find(
        (item) =>
          item.kind.case === "user" &&
          !item.kind.value.attachedTo &&
          !item.kind.value.steer &&
          stripAttachedLines(item.kind.value.text, original?.files) === localText &&
          state.liveIds.includes(item.id),
      );
      if (live) recorded.set(current.sentId, live.id);
    }
    for (const [id, item] of recorded) {
      const preview = previews.get(id);
      if (preview) extra[item] = preview;
    }
    const outbox = state.unsent.filter(
      (m) =>
        m.session === state.selected &&
        !(m.sentId && (queued.has(m.sentId) || recorded.has(m.sentId))),
    );
    const held = new Set(outbox.map((m) => m.sentId));
    // A queue receipt can settle the outbox before the turn mirror catches up.
    const pending = [
      ...recent.filter((entry) => {
        if (discarded.has(entry.id)) return false;
        const status = mine.get(entry.id);
        return (
          queued.has(entry.id) ||
          status === Delivery.QUEUED ||
          (status === Delivery.STARTED &&
            !rewound.has(entry.id) &&
            (!started.has(entry.id) || (state.catchingUp && current?.sentId === entry.id))) ||
          status === Delivery.STEERED ||
          status === Delivery.UNCONFIRMED
        );
      }),
      ...local,
    ].filter((entry) => !held.has(entry.id) && !recorded.has(entry.id));
    return { entries, originals, outbox, pending, previews, sources, extra, queued, mine };
  });
}
