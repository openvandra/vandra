// Extracts and folds ui_show tool results from a Vandra transcript, anchors each
// surface to its tool call, and reconciles cross-device answered state from
// subsequent user messages or turn prompts.

import { type Item, SentMessage_State, type Turn } from "@vandra/app";
import { indexTranscript } from "../client/turns.ts";
import { cardPrefix, isCardReceipt } from "./receipt.ts";
export type QueueEntry = { text: string; sentId?: string; command?: unknown };

export const UI_SHOW_TOOL = /(^|[_.])ui_show$/;

export function isUiShowTool(tool: string, nodeTool?: string): boolean {
  return nodeTool === "ui_show" || UI_SHOW_TOOL.test(tool);
}

export type A2uiTranscriptEntry = {
  /** Key identifying this card instance (surfaceId or fallback tool-call item id). */
  cardKey: string;
  /** ToolCall item ID where this card renders inline in the turn. */
  anchorItemId: string;
  surfaceId?: string;
  created?: boolean;
  messages?: string;
  batchSizes?: string;
  index: number;
  readOnly?: boolean;
  warning?: string;
  /** Validation or parse error message if the payload could not be displayed. */
  error?: string;
  /** Plain-text fallback text if present. */
  fallbackText?: string;
  /** Reconciled answer from a later user message in the synced transcript (cross-device). */
  answeredSummary?: string;
};

export function needsEarlierCardHistory(
  entry: A2uiTranscriptEntry | undefined,
  history: { moreHistory: boolean; historyLimited: boolean; transcriptBase?: bigint },
) {
  return (
    !entry?.created &&
    (history.moreHistory || history.historyLimited || (history.transcriptBase ?? 0n) > 0n)
  );
}

export class CardTranscript extends Map<string, A2uiTranscriptEntry> {
  readonly deleted = new Set<string>();
  readonly confirmed = new Set<string>();
}

// Cache transport decoding by tool item and immutable result bytes. A fold
// also depends on the preceding batch of that surface, never another card.
type Batch = {
  id: string;
  wire: string;
  bytes: number;
  count: number;
  components: number;
  created: boolean;
  hasDelete: boolean;
  endsDeleted: boolean;
  readOnly: boolean;
};
type Fold = { entry: A2uiTranscriptEntry; bytes: number; count: number; components: number };
type CacheRow = {
  output: string;
  error: boolean;
  fallbackText?: string;
  batch?: Batch;
  index?: number;
  previous?: Fold;
  folded?: Fold;
  answered?: A2uiTranscriptEntry;
};
export type CardCache = Map<string, CacheRow>;
function decode(output: string, error: boolean, onParse?: () => void): CacheRow {
  const row: CacheRow = { output, error };
  if (error) return row;
  try {
    onParse?.();
    const wrapper = JSON.parse(output);
    const payload = wrapper?.a2ui;
    row.fallbackText = typeof wrapper?.text === "string" ? wrapper.text : undefined;
    const id = payload?.surfaceId;
    const batch = payload?.catalogMessages ?? payload?.messages;
    if (typeof id !== "string" || !id || !Array.isArray(batch) || !batch.length) return row;
    let components = 0;
    let created = false;
    let hasDelete = false;
    let endsDeleted = false;
    for (const message of batch) {
      if (message?.deleteSurface?.surfaceId === id) {
        hasDelete = true;
        endsDeleted = true;
        created = false;
      }
      if (message?.createSurface) created = message.createSurface.surfaceId === id;
      if (message?.createSurface || message?.updateComponents) endsDeleted = false;
      const children = (message?.createSurface ?? message?.updateComponents)?.components;
      if (Array.isArray(children)) components += children.length;
    }
    const wire = JSON.stringify(batch);
    row.batch = {
      id,
      wire,
      bytes: new TextEncoder().encode(wire).length,
      count: batch.length,
      components,
      created,
      hasDelete,
      endsDeleted,
      readOnly: Array.isArray(payload.catalogMessages),
    };
  } catch {
    // A corrupt or incomplete historical result only invalidates its own row.
  }
  return row;
}

function fold(row: CacheRow, index: number, anchor: string, previous?: Fold): Fold {
  if (row.folded && row.index === index && row.previous === previous) return row.folded;
  row.index = index;
  row.previous = previous;
  row.answered = undefined;
  const { batch, fallbackText } = row;
  if (!batch) {
    row.folded = {
      entry: {
        index,
        anchorItemId: anchor,
        cardKey: `err:${anchor}`,
        error: row.error ? row.output.slice(0, 512) : "invalid tool result",
        fallbackText,
      },
      bytes: 0,
      count: 0,
      components: 0,
    };
    return row.folded;
  }
  const bytes = batch.bytes + (previous ? previous.bytes - 1 : 0);
  const count = batch.count + (previous?.count ?? 0);
  const components = batch.components + (previous?.components ?? 0);
  const limit =
    bytes > 32768
      ? "32 KiB"
      : count > 16
        ? "16 messages"
        : components > 64
          ? "64 components"
          : undefined;
  if (previous?.entry.readOnly) {
    row.folded = {
      ...previous,
      entry: { ...previous.entry, warning: "Update skipped. Replace a data card with a new card." },
    };
    return row.folded;
  }
  if (previous && limit) {
    row.folded = {
      ...previous,
      entry: { ...previous.entry, warning: `Update skipped. The card would exceed ${limit}.` },
    };
    return row.folded;
  }
  const messages = previous
    ? `${previous.entry.messages!.slice(0, -1)},${batch.wire.slice(1)}`
    : batch.wire;
  const entry: A2uiTranscriptEntry = {
    index: previous?.entry.index ?? index,
    anchorItemId: previous?.entry.anchorItemId ?? anchor,
    cardKey: previous?.entry.cardKey ?? `${anchor}:${batch.id}`,
    messages,
    surfaceId: batch.id,
    created: previous?.entry.created ?? batch.created,
    batchSizes: previous
      ? `${previous.entry.batchSizes ?? previous.count},${batch.count}`
      : undefined,
    readOnly: batch.readOnly,
    fallbackText: fallbackText ?? previous?.entry.fallbackText,
  };
  row.folded = { entry, bytes, count, components };
  return row.folded;
}

function summarizeUserReply(text: string): string {
  const clean = text.trim();
  if (!clean) return "Answered";
  const stripped = clean.replace(/^Selected:\s*/i, "").trim();
  const firstLine = stripped.split(/\r?\n/)[0]?.trim() || stripped;
  return firstLine.length > 120 ? `${firstLine.slice(0, 120)}…` : firstLine;
}

/**
 * Fold all ui_show tool calls/results across the transcript into a map keyed by
 * the anchor ToolCall item.id. Surfaces updated by later ui_show calls stay anchored
 * where the surface was first created; deleted surfaces are omitted from rendering.
 */
export function collectA2uiTranscript(
  items: readonly Item[],
  turnRecords: readonly Turn[] = [],
  queue: readonly QueueEntry[] = [],
  options: {
    cache?: CardCache;
    incomplete?: boolean;
    onParse?: () => void;
    byItem?: ReadonlyMap<string, Turn>;
    liveMatches?: ReadonlyMap<string, Turn>;
    offsets?: ReadonlyMap<string, bigint>;
    sent?: readonly { state: SentMessage_State; sentId: string }[];
  } = {},
): CardTranscript {
  // The shared index keeps references. Reading output here would join
  // the lazy buffer for every running tool, even unrelated shell output.
  const { results: resultsByCallId } = indexTranscript(items, []);

  const byAnchor = new CardTranscript();
  const anchors = new Map<string, Fold>();
  const sources = new Map<string, CacheRow>();
  const cache = options.cache ?? new Map<string, CacheRow>();
  const active = new Set<string>();
  for (const [index, item] of items.entries()) {
    if (item.kind.case !== "toolCall") continue;
    const call = item.kind.value;
    if (!isUiShowTool(call.tool, call.nodeTool)) continue;
    const result = resultsByCallId.get(call.callId);
    if (!result || result.running) continue;
    active.add(item.id);
    let row = cache.get(item.id);
    if (!row || row.output !== result.output || row.error !== result.error) {
      row = decode(result.output, result.error, options.onParse);
      cache.set(item.id, row);
    }
    const batch = row.batch;
    if (batch?.hasDelete) byAnchor.deleted.add(batch.id);
    if (batch?.created || batch?.hasDelete) {
      const old = anchors.get(batch.id);
      if (old) byAnchor.delete(old.entry.anchorItemId);
      anchors.delete(batch.id);
    }
    if (batch?.endsDeleted) continue;
    const current = fold(row, index, item.id, batch ? anchors.get(batch.id) : undefined);
    if (batch) anchors.set(batch.id, current);
    byAnchor.set(current.entry.anchorItemId, current.entry);
    sources.set(current.entry.anchorItemId, row);
  }
  for (const key of cache.keys()) if (!active.has(key)) cache.delete(key);

  if (options.incomplete) return byAnchor;
  const cards = Array.from(byAnchor.values()).filter((e) => e.messages && !e.readOnly);
  const tagged = new Map(cards.map((c) => [cardPrefix(c.cardKey), c]));
  // Never consume an answer twice. An item's log offset identifies the turn
  // that owns it, even when many turns have the same prompt.
  const paired = new Set<string>();
  const replies = new Map<string, string>();
  const assign = (sentId: string | undefined, text: string, index: number) => {
    if (isCardReceipt(sentId)) byAnchor.confirmed.add(sentId);
    const target = isCardReceipt(sentId)
      ? tagged.get(sentId.slice(0, 8))
      : /^Selected:\s*\S/i.test(text.trim())
        ? cards.findLast((c) => c.index < index)
        : undefined;
    if (!target || !text.trim() || replies.has(target.cardKey)) return;
    replies.set(target.cardKey, summarizeUserReply(text));
  };
  for (const [index, item] of items.entries()) {
    if (item.kind.case !== "user" || item.kind.value.attachedTo || item.kind.value.steer) continue;
    const turn = options.byItem?.get(item.id) ?? options.liveMatches?.get(item.id);
    if (turn?.external || turn?.rewound || turn?.dismissed) continue;
    if (turn) paired.add(turn.id);
    assign(turn?.sentId, item.kind.value.text, index);
  }
  for (const turn of turnRecords) {
    if (turn.external || turn.rewound || turn.dismissed || paired.has(turn.id)) continue;
    if (isCardReceipt(turn.sentId)) {
      assign(turn.sentId, turn.prompt, items.length);
      continue;
    }
    if (!turn.outcome && /^Selected:\s*\S/i.test(turn.prompt.trim())) {
      let index = items.length;
      if (options.offsets) {
        const at = items.findIndex((item) => (options.offsets?.get(item.id) ?? -1n) >= turn.start);
        if (at >= 0) index = at;
      }
      assign(turn.sentId, turn.prompt, index);
    }
  }
  // The queue mirror can advance before the turn mirror. A started write
  // remains locked until the matching turn supplies its actual summary.
  for (const record of options.sent ?? []) {
    if (record.state === SentMessage_State.QUEUED || record.state === SentMessage_State.STARTED)
      byAnchor.confirmed.add(record.sentId);
    if (record.state !== SentMessage_State.STARTED || !tagged.has(record.sentId.slice(0, 8)))
      continue;
    if (!turnRecords.some((t) => t.sentId === record.sentId))
      assign(record.sentId, "Answered", items.length);
  }
  for (const q of queue) if (!q.command) assign(q.sentId, q.text, items.length);
  for (const card of cards) {
    const answer = replies.get(card.cardKey);
    if (answer) {
      const row = sources.get(card.anchorItemId)!;
      if (row.answered?.answeredSummary !== answer)
        row.answered = { ...card, answeredSummary: answer };
      byAnchor.set(card.anchorItemId, row.answered);
    }
  }
  return byAnchor;
}
