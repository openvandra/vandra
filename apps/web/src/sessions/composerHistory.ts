import type { Guest, TranslationCopy } from "@vandra/app";
import { outgoingCopy } from "./translation.ts";
import type { Row } from "./turns.ts";

const limit = 100;

export function sentMessageHistory(
  rows: readonly Row[],
  ownsGuest?: (guest: Guest) => boolean,
  copies: readonly TranslationCopy[] = [],
): string[] {
  const history: string[] = [];
  for (let i = rows.length - 1; i >= 0 && history.length < limit; i--) {
    const row = rows[i];
    if (row?.kind !== "user" || row.entry.live || !row.entry.text.trim()) continue;
    const guest = row.entry.guest;
    if (ownsGuest ? guest && ownsGuest(guest) : !guest)
      history.push(outgoingCopy(copies, row.entry.text, row.turn)?.text ?? row.entry.text);
  }
  return history;
}
