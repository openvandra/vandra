import type { Attachment, Guest, Item, Session, Turn } from "@vandra/app";
import { promptPlacements } from "./views/turnPrompts.ts";
import { turnRecordsForItems } from "./views/turnTiming.ts";

const limit = 100;
const attachedLine = /^\[Attached: (.+)\]$/;
// Agents that record a steer as an unmarked user item within the turn range.
const unmarkedSteers = new Set(["codex", "pi"]);

export type ComposerHistoryInput = {
  session?: Session;
  items: readonly Item[];
  liveIds?: readonly string[];
  turnRecords?: readonly Turn[];
  turnsReady: boolean;
  itemOffsets?: ReadonlyMap<string, bigint>;
  transcriptBase?: bigint;
  transcriptEpoch?: Uint8Array;
  ownsGuest?: (guest: Guest) => boolean;
};

type UserEntry = { text: string; guest?: Guest; attachments?: readonly Attachment[] };

// Drop trailing "[Attached: path]" lines the Node appended for this turn's files.
function withoutAttachedLines(text: string, attachments?: readonly Attachment[]): string {
  if (!attachments?.length) return text;
  const lines = text.split("\n");
  let end = lines.length;
  while (end > 0) {
    const path = attachedLine.exec(lines[end - 1] ?? "")?.[1];
    if (!path || !attachments.some((file) => file.name === path.split("/").at(-1))) break;
    end--;
  }
  return end === lines.length ? text : lines.slice(0, end).join("\n").replace(/\n+$/, "");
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
  turnsReady,
  itemOffsets,
  transcriptBase,
  transcriptEpoch,
  ownsGuest,
}: ComposerHistoryInput): string[] {
  // Guest attribution and watch filtering depend on synced turn records.
  if (!turnsReady) return [];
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
        ).filter((placement) => Boolean(placement.turn.outcome) && !placement.turn.watch)
      : [];

  const entries: UserEntry[] = [];
  let placementIndex = 0;

  const pushPlacementsBefore = (index: number) => {
    while (placementIndex < placements.length && placements[placementIndex]!.before <= index) {
      const turn = placements[placementIndex]!.turn;
      placementIndex++;
      entries.push({ text: turn.prompt, guest: turn.guest, attachments: turn.attachments });
    }
  };

  for (let i = 0; i < items.length; i++) {
    pushPlacementsBefore(i);
    const item = items[i]!;
    if (item.kind.case !== "user" || live.has(item.id)) continue;
    const user = item.kind.value;
    // Skip duplicate agent-read attachment items while preserving the original
    // mention text in the message that triggered them.
    if (user.attachedTo) continue;
    const turn = records?.get(item.id);
    const offset = itemOffsets?.get(item.id);
    if (turn?.watch && !user.steer && offset === turn.start) continue;
    // Steers belong to the turn they joined and carry no sender attribution; match web by skipping them.
    if (
      turn &&
      (user.steer ||
        (unmarkedSteers.has(session?.agent ?? "") && offset !== undefined && offset > turn.start))
    )
      continue;
    entries.push({ text: user.text, guest: turn?.guest, attachments: turn?.attachments });
  }
  pushPlacementsBefore(items.length);

  const history: string[] = [];
  for (let i = entries.length - 1; i >= 0 && history.length < limit; i--) {
    const entry = entries[i]!;
    const text = withoutAttachedLines(entry.text, entry.attachments);
    if (!text.trim()) continue;
    const guest = entry.guest;
    if (ownsGuest ? guest && ownsGuest(guest) : !guest) history.push(text);
  }
  return history;
}
