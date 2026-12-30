import type { Unsent } from "../client/outbox.ts";
import { sharedText } from "./messages.ts";
import type { PendingMessageRow } from "./SessionView.tsx";

export function outboxRow(
  m: Unsent,
  actions: { check: () => void; dismiss: () => void; putBack?: () => void },
  attachments: PendingMessageRow["attachments"] = [],
): PendingMessageRow {
  const sending = m.status === "pending" || m.status === "accepted";
  const uncertain = m.status === "uncertain" || m.status === "stale";
  const card = m.cardReply;
  return {
    key: card || !m.sentId ? `outbox:${m.id}` : m.sentId,
    sentId: m.sentId,
    cardReply: card,
    text: m.text,
    attachments,
    status: sending ? "sending" : uncertain ? "uncertain" : "failed",
    statusLabel:
      m.status === "accepted"
        ? "Accepted by Node; waiting for its recorded outcome."
        : m.status === "pending"
          ? sharedText("unsent.sending")
          : uncertain && card && !m.unverified
            ? "Uncertain"
            : sharedText("unsent.title"),
    detail: sending ? undefined : m.error || "This saved message needs your review.",
    note:
      sending || m.unverified
        ? undefined
        : "Dismissing does not cancel a message the Node may have received.",
    onCheck: uncertain && !m.unverified ? actions.check : undefined,
    onDismiss: actions.dismiss,
    onPutBack: sending || card ? undefined : actions.putBack,
  };
}
