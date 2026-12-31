import type { Guest, Item, Session, Turn } from "@vandra/app";
import { promptPlacements } from "./views/turnPrompts.ts";
import { turnRecordsForItems } from "./views/turnTiming.ts";

const limit = 100;

export type ComposerHistoryInput = {
  session?: Session;
  items: readonly Item[];
  liveIds?: readonly string[];
  turnRecords?: readonly Turn[];
  itemOffsets?: ReadonlyMap<string, bigint>;
  transcriptBase?: bigint;
  transcriptEpoch?: Uint8Array;
  ownsGuest?: (guest: Guest) => boolean;
};

type UserEntry = { text: string; guest?: Guest };

function withoutMention(text: string, mention: string): string {
  const at = text.indexOf(mention);
  if (!mention || at < 0 || /\S/.test(text[at + mention.length] ?? " ")) return text;
  return `${text.slice(0, at).trimEnd()} ${text.slice(at + mention.length).trimStart()}`.trim();
}

export function sameHistory(
  previous: readonly string[] | undefined,
  next: readonly string[],
): boolean {
  return (
    previous !== undefined &&
    previous.length === next.length &&
    previous.every((text, index) => text === next[index])
  );
}

export function sentMessageHistory({
  session,
  items,
  liveIds,
  turnRecords,
  itemOffsets,
  transcriptBase,
  transcriptEpoch,
  ownsGuest,
}: ComposerHistoryInput): string[] {
  const live = new Set(liveIds);
  const records =
    turnRecords && itemOffsets && transcriptEpoch
      ? turnRecordsForItems(turnRecords, itemOffsets, transcriptEpoch)
      : undefined;
  const placements =
    session && turnRecords && itemOffsets && transcriptEpoch
      ? promptPlacements(
          session,
          turnRecords,
          items,
          itemOffsets,
          transcriptBase ?? 0n,
          transcriptEpoch,
        ).filter((placement) => Boolean(placement.turn.outcome))
      : [];

  const entries: UserEntry[] = [];
  const byId = new Map<string, UserEntry>();
  const joined = new Map<string, string>();
  let placementIndex = 0;

  const pushPlacementsBefore = (index: number) => {
    while (placementIndex < placements.length && placements[placementIndex]!.before <= index) {
      const turn = placements[placementIndex]!.turn;
      placementIndex++;
      entries.push({ text: turn.prompt, guest: turn.guest });
    }
  };

  for (let i = 0; i < items.length; i++) {
    pushPlacementsBefore(i);
    const item = items[i]!;
    if (item.kind.case !== "user" || live.has(item.id)) continue;
    const user = item.kind.value;
    if (user.attachedTo) {
      const targetId = joined.get(user.attachedTo) ?? user.attachedTo;
      const target = byId.get(targetId);
      if (target) {
        joined.set(item.id, targetId);
        target.text = withoutMention(target.text, user.text);
      }
      continue;
    }
    const entry: UserEntry = { text: user.text, guest: records?.get(item.id)?.guest };
    byId.set(item.id, entry);
    entries.push(entry);
  }
  pushPlacementsBefore(items.length);

  const history: string[] = [];
  for (let i = entries.length - 1; i >= 0 && history.length < limit; i--) {
    const entry = entries[i]!;
    if (!entry.text.trim()) continue;
    const guest = entry.guest;
    if (ownsGuest ? guest && ownsGuest(guest) : !guest) history.push(entry.text);
  }
  return history;
}
