import { SentMessage_State, type Turn } from "@vandra/app";
import type { NativeClient, Snapshot } from "../client/client.ts";
import type { Unsent } from "../client/outbox.ts";
import { ownModelUnavailable, sessionAccountIssue } from "../client/own-model.ts";
import { type LocalSend, localSendsFor, UnverifiedReply } from "../local-sends.ts";
import { promptPlacements } from "../views/turnPrompts.ts";
import { turnRecordsForItems } from "../views/turnTiming.ts";
import { cardPrefix } from "./receipt.ts";
import { collectA2uiTranscript, needsEarlierCardHistory } from "./transcript.ts";

export const answeredElsewhere = "This card was already answered. This reply was not sent.";

export function cardQueue(s: Snapshot) {
  if (s.queued === undefined) return [];
  return s.queueStarting ? [s.queueStarting, ...(s.queueEntries ?? [])] : (s.queueEntries ?? []);
}

// A receipt can precede the turn or outlive the card in loaded history.
export function hasCardReceipt(s: Snapshot, id: string) {
  const matches = (other?: string) => other !== id && other?.startsWith(id.slice(0, 8));
  return (
    cardQueue(s).some((q) => !q.command && matches(q.sentId)) ||
    s.turnRecords.some((t) => !t.external && !t.rewound && !t.dismissed && matches(t.sentId)) ||
    s.sent?.some(
      (r) =>
        matches(r.sentId) &&
        (r.state === SentMessage_State.QUEUED ||
          (r.state === SentMessage_State.STARTED &&
            !s.turnRecords.some((t) => t.sentId === r.sentId))),
    ) === true
  );
}

function cardStatus(s: Snapshot, id: string) {
  if (hasCardReceipt(s, id)) return "answered";
  const liveMatches = new Map<string, Turn>();
  const session = s.sessions.find((item) => item.id === s.selected);
  if (session)
    promptPlacements(
      session,
      s.turnRecords,
      s.items,
      s.itemOffsets,
      s.transcriptBase,
      s.transcriptEpoch,
      liveMatches,
    );
  const entries = collectA2uiTranscript(s.items, s.turnRecords, cardQueue(s), {
    byItem: turnRecordsForItems(s.turnRecords, s.itemOffsets, s.transcriptEpoch),
    liveMatches,
    offsets: s.itemOffsets,
    sent: s.sent,
  });
  const card = Array.from(entries.values()).find((e) => id.startsWith(cardPrefix(e.cardKey)));
  if (needsEarlierCardHistory(card, s)) return "unverified";
  return card?.answeredSummary ? "answered" : "ready";
}

// Keep a card in the same FIFO as an earlier upload. Capture its destination
// at the click, including when the client later switches to another Node.
export function sendCardReply(
  client: NativeClient,
  snapshot: Pick<Snapshot, "networkId" | "nodeId" | "selected" | "transcriptEpoch">,
  text: string,
  sentId: string,
  replace?: readonly string[],
  waiting?: () => void,
) {
  const { networkId: network, nodeId: node, selected: session } = snapshot;
  const epoch = snapshot.transcriptEpoch.toString();
  let answeredOnLeave = false;
  const verify = (pending?: LocalSend) => {
    const s = client.snapshot;
    const status = answeredOnLeave
      ? "answered"
      : s.networkId === network &&
          s.nodeId === node &&
          s.selected === session &&
          s.transcriptEpoch.toString() === epoch &&
          client.replyHistoryReady
        ? cardStatus(s, sentId)
        : "unverified";
    if (status === "unverified") throw new UnverifiedReply();
    if (status === "answered") {
      if (pending) pending.superseded = true;
      throw new Error(answeredElsewhere);
    }
    const liveSession =
      client.network?.node(node)?.sessions.get(session) ??
      s.sessions.find((item) => item.id === session);
    const liveAgent = s.agents.find((item) => item.id === liveSession?.agent);
    if (liveSession?.elsewhere) throw new Error("This conversation is running elsewhere.");
    if (ownModelUnavailable(liveAgent, liveSession?.provider ?? "", liveSession))
      throw new Error("Choose another model before sending.");
    if (sessionAccountIssue(liveAgent, s.providers, liveSession?.provider ?? "", liveSession))
      throw new Error("Sign in to this account before sending.");
  };
  return new Promise<"persisted">((resolve, reject) => {
    verify();
    const queue = localSendsFor(client);
    // A local failure has a receipt ID, not an Outbox command ID. Only
    // replace matching failures in this scope. Leave other IDs to the
    // Outbox, which checks and swaps durable rejections atomically.
    const previous = replace?.length
      ? queue
          .forScope(network, node, session)
          .filter(
            (m) =>
              m.status === "failed" &&
              replace.includes(m.id) &&
              m.cardReply &&
              m.id.slice(0, 8) === sentId.slice(0, 8),
          )
      : [];
    const durable = replace?.filter((id) => !previous.some((m) => m.id === id));
    const entry = queue.enqueue({
      cardReply: true,
      retainOnFailure: true,
      network,
      node,
      session,
      sentId,
      text,
      parts: [{ text }],
      files: [],
      attachments: new Map(),
      steer: false,
      talk: false,
      onLeave: (s) => {
        answeredOnLeave ||= s.replyHistoryReady && cardStatus(s, sentId) === "answered";
      },
      send: (m, owns) =>
        client.sendTo(session, text, [], false, node, undefined, sentId, owns, durable, true, () =>
          verify(m),
        ),
      onSent: () => resolve("persisted"),
      onFailed: (_, error) => reject(error),
      onUncertain: () => reject(new Error("Delivery is uncertain.")),
      onDropped: () => reject(new Error("The Node is no longer available.")),
    });
    if (entry.startedAtMs === undefined) waiting?.();
    for (const m of previous) queue.dismiss(m.id);
  });
}

// A remounted view must stay locked while an earlier upload is still running.
// The outbox takes over as soon as the write has been stored.
export function cardWrites(unsent: readonly Unsent[], pending: readonly LocalSend[]): Unsent[] {
  const writes = unsent.filter((row) => row.cardReply);
  for (const m of pending) {
    if (m.superseded || !m.cardReply || unsent.some((row) => row.sentId === m.id)) continue;
    writes.push({
      local: true,
      unverified: m.unverified,
      cardReply: true,
      atMs: m.startedAtMs,
      id: m.id,
      sentId: m.id,
      session: m.session,
      text: m.text,
      status: m.status === "sending" ? "pending" : m.status === "failed" ? "rejected" : "uncertain",
      error: m.error,
    });
  }
  return writes;
}
