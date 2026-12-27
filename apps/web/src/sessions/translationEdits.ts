import { type CommandOutcome, Failure } from "@openvandra/keywire/state";
import { type Guest, type QueuedMessage, type Shared, scopedId } from "@vandra/app";
import { t } from "../shared/messages.ts";
import { shareId } from "./guestModel.ts";
import { type QueuedRefs, queuedRefs } from "./queuedRefs.ts";

export type TranslationEdit = {
  key: string;
  attempt: string | undefined;
  expiresMs: bigint;
  refs: QueuedRefs;
  text: string;
  waiting: boolean;
  error: string;
};

// A failed steer can move from the transcript to the queue while being edited.
// Keep the original mention bindings and revision across both views.
const maxEdits = 32;
let expiry: ReturnType<typeof setTimeout> | undefined;
let edits = new Map<string, TranslationEdit>();
const listeners = new Set<() => void>();

export const sharedEditNode = (shared: Shared) =>
  `${shareId(shared.reach!.nodeKey)}/share/${shareId(shared.id)}`;

export const editKey = (node: string, session: string, id: bigint) =>
  scopedId(node, `${session}:${id}`);

export function subscribeEdits(listener: () => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export const currentEdits = (): ReadonlyMap<string, TranslationEdit> => edits;

function publish(next: Map<string, TranslationEdit>) {
  // A guest connection closes on navigation. Its edits still expire on time.
  clearTimeout(expiry);
  const now = BigInt(Date.now());
  let earliest = 0n;
  for (const [key, { expiresMs }] of next) {
    if (!expiresMs) continue;
    if (expiresMs <= now) next.delete(key);
    else if (!earliest || expiresMs < earliest) earliest = expiresMs;
  }
  if (earliest) {
    expiry = setTimeout(
      () => publish(new Map(edits)),
      Math.min(Number(earliest - now), 2_147_483_647),
    );
  }
  edits = next;
  for (const listener of listeners) listener();
}

function reclaimable(edit: TranslationEdit) {
  return !edit.waiting && edit.text === edit.refs.shown;
}

export function editLimitReached(snapshot: ReadonlyMap<string, TranslationEdit>) {
  return snapshot.size >= maxEdits && ![...snapshot.values()].some(reclaimable);
}

export function beginEdit(key: string, entry: QueuedMessage, expiresMs = 0n) {
  if (edits.has(key)) return true;
  const next = new Map(edits);
  if (next.size >= maxEdits) {
    const spare = [...next.values()].find(reclaimable);
    if (!spare) return false;
    next.delete(spare.key);
  }
  const refs = queuedRefs(entry.text);
  next.set(key, {
    key,
    attempt: entry.translation?.attempt,
    expiresMs,
    refs,
    text: refs.shown,
    waiting: false,
    error: "",
  });
  publish(next);
  return true;
}

// A response from an old editor must never clear a newer edit.
export function updateEdit(
  edit: TranslationEdit,
  change: { text: string } | { waiting: boolean; error: string } | "cancel" | "saved",
) {
  if (edits.get(edit.key) !== edit || (edit.waiting && change === "cancel")) return;
  const next = new Map(edits);
  next.delete(edit.key);
  const updated = typeof change === "string" ? undefined : { ...edit, ...change };
  if (updated) next.set(edit.key, updated);
  publish(next);
  return updated;
}

export async function submitEdit(
  edit: TranslationEdit,
  send: (text: string) => Promise<CommandOutcome> | Promise<void>,
) {
  if (edit.waiting) return;
  const pending = updateEdit(edit, { waiting: true, error: "" });
  if (!pending) return;
  try {
    const out = await send(edit.refs.restore(edit.text));
    if (out && !out.accepted) {
      updateEdit(pending, {
        waiting: false,
        error: t("command.rejected", { message: out.message }),
      });
    } else updateEdit(pending, "saved");
  } catch (error) {
    updateEdit(pending, {
      waiting: false,
      error:
        edit.attempt === undefined
          ? t("command.rejected", { message: String(error) })
          : t(error instanceof Failure ? "translation.rejected" : "translation.unknown"),
    });
  }
}

export function forgetSharedEdits(shared: Shared) {
  const prefix = scopedId(sharedEditNode(shared), "");
  const next = new Map(edits);
  for (const key of next.keys()) if (key.startsWith(prefix)) next.delete(key);
  if (next.size !== edits.size) publish(next);
}

export function forgetTranslationEdits() {
  publish(new Map());
}

export function needsOriginalChoice(entry: QueuedMessage) {
  if (!entry.translation?.held) return false;
  const settings = entry.translation.settings;
  const base = (language: string) => language.toLowerCase().split("-")[0];
  return !settings || base(settings.mine) === base(settings.ai);
}

export function canSendOriginal(entry: QueuedMessage, own?: (guest: Guest | undefined) => boolean) {
  return needsOriginalChoice(entry) && (!own || own(entry.guest));
}
