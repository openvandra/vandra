import { type Guest, type QueuedMessage, scopedId } from "@vandra/app";
import { type QueuedRefs, queuedRefs } from "./queuedRefs.ts";

export type TranslationEdit = {
  key: string;
  attempt: string;
  refs: QueuedRefs;
  text: string;
  waiting: boolean;
  error: string;
};

// A failed steer can move from the transcript to the queue while being edited.
// Keep the original mention bindings and revision across both views.
const maxEdits = 32;
let edits = new Map<string, TranslationEdit>();
const listeners = new Set<() => void>();

export const editKey = (node: string, session: string, id: bigint) =>
  scopedId(node, `${session}:${id}`);

export function subscribeEdits(listener: () => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export const currentEdits = (): ReadonlyMap<string, TranslationEdit> => edits;

function publish(next: Map<string, TranslationEdit>) {
  edits = next;
  for (const listener of listeners) listener();
}

export function beginEdit(key: string, entry: QueuedMessage) {
  if (!entry.translation || edits.has(key)) return;
  const refs = queuedRefs(entry.text);
  const next = new Map(edits);
  if (next.size >= maxEdits) next.delete(next.keys().next().value!);
  next.set(key, {
    key,
    attempt: entry.translation.attempt,
    refs,
    text: refs.shown,
    waiting: false,
    error: "",
  });
  publish(next);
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
