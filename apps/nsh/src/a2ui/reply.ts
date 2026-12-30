import { Uncertain } from "@openvandra/keywire/state";
import type { Unsent } from "../client/outbox.ts";
import { cardPrefix, receipt } from "./receipt.ts";
import type { A2uiTranscriptEntry, CardTranscript } from "./transcript.ts";

const draftLimit = 64;
type Draft = {
  edits: string;
  anchor: string;
  surfaceId: string;
  answered: boolean;
  sentId?: string;
};

export type A2uiReplyStatus = "waiting" | "sending" | "sent" | "failed" | "uncertain";
const uncertain = "Result uncertain. Check the conversation before sending again.";
export type A2uiReplyState = {
  status: A2uiReplyStatus;
  summary: string;
  cardKey: string;
  sentId: string;
  replyText: string;
  error: string;
  // Either a retained local queue entry or an Outbox command.
  durableId?: string;
  failedWrite?: string;
  unverified?: boolean;
  previousFailures?: string[];
};
export type A2uiSendFn = (
  text: string,
  sentId: string,
  replace?: readonly string[],
  waiting?: () => void,
) => Promise<void> | Promise<"persisted">;
export type DismissWrite = (id: string) => Promise<void>;

// Optimistic state only bridges the click to the durable outbox and mirrors.
// A restored card derives its lock from those sources without a local submit.
export class A2uiReplyController {
  constructor(private readonly timeoutMs = 15000) {}
  #states = new Map<string, A2uiReplyState>();
  #drafts = new Map<string, Draft>();
  #listeners = new Set<(key: string) => void>();
  #timers = new Map<string, ReturnType<typeof setTimeout>>();
  #disposed = false;

  edits(key: string) {
    return this.#drafts.get(key)?.edits;
  }
  saveEdits(key: string, card: A2uiTranscriptEntry, edits: string) {
    if (!card.surfaceId) return;
    this.#drafts.delete(key);
    // Native edits are compact [surfaceId, edits] tuples. Avoid parsing each keystroke.
    if (edits.endsWith(",[]]")) return;
    this.#drafts.set(key, {
      edits,
      anchor: card.anchorItemId,
      surfaceId: card.surfaceId,
      answered: false,
    });
    if (this.#drafts.size > draftLimit) {
      const oldest = this.#drafts.keys().next().value!;
      const answered = Array.from(this.#drafts).find(([, draft]) => draft.answered);
      this.#drafts.delete(answered?.[0] ?? oldest);
    }
  }
  clearDrafts() {
    this.#drafts.clear();
  }
  syncDrafts(history: CardTranscript, outbox: readonly Unsent[]) {
    for (const [key, draft] of this.#drafts) {
      const card = history.get(draft.anchor);
      if (card) draft.answered = Boolean(card.answeredSummary);
      // Only the complete local receipt confirms our write. A prefix or
      // matching prompt can change as more of the conversation arrives.
      const removed = history.deleted.has(draft.surfaceId) && card?.surfaceId !== draft.surfaceId;
      const confirmed =
        draft.sentId &&
        (history.confirmed.has(draft.sentId) ||
          outbox.some(
            (row) => row.cardReply && row.sentId === draft.sentId && row.status === "accepted",
          ));
      if (removed || confirmed) this.#drafts.delete(key);
    }
  }

  subscribe(listener: (key: string) => void) {
    this.#listeners.add(listener);
    return () => {
      this.#listeners.delete(listener);
    };
  }
  dispose() {
    this.#disposed = true;
    for (const timer of this.#timers.values()) clearTimeout(timer);
    this.#timers.clear();
    this.#states.clear();
    this.clearDrafts();
    this.#listeners.clear();
  }
  get(key: string) {
    return this.#states.get(key);
  }
  #put(key: string, state?: A2uiReplyState) {
    if (this.#disposed) return;
    const timer = this.#timers.get(key);
    if (timer !== undefined) {
      clearTimeout(timer);
      this.#timers.delete(key);
    }
    if (state?.status === "sent" && this.#drafts.get(key)?.sentId === state.sentId)
      this.#drafts.delete(key);
    if (state) this.#states.set(key, state);
    else this.#states.delete(key);
    for (const listener of this.#listeners) listener(key);
  }
  #watch(key: string, state: A2uiReplyState, age = 0) {
    const timer = setTimeout(
      () => {
        if (this.get(key) === state)
          this.#put(key, { ...state, status: "uncertain", error: uncertain });
      },
      Math.max(0, this.timeoutMs - age),
    );
    this.#timers.set(key, timer);
  }
  reconcile(key: string, answered: boolean, outbox: readonly Unsent[], cardKey = key) {
    const local = this.get(key);
    if (answered) {
      if (local) this.#put(key);
      return;
    }
    if (local?.status === "sending" && local.failedWrite) return;
    const prefix = cardPrefix(cardKey);
    // Older clients could leave multiple rejected writes for one card.
    // A rejection never grants permission to duplicate an unresolved write.
    const matching = outbox.filter((row) => row.cardReply && row.sentId?.startsWith(prefix));
    const exact = matching.find((row) => row.sentId === local?.sentId);
    // A fresh click can precede persistence. A displayed durable write,
    // however, must release its lock when dismissed outside this component.
    if (local && !local.durableId && !exact) return;
    const unresolved = matching.find((row) => row.status !== "rejected");
    const held =
      exact && exact.status !== "rejected" ? exact : (unresolved ?? exact ?? matching.at(-1));
    if (!held?.sentId) {
      if (local?.durableId) this.#put(key);
      return;
    }
    const same = local?.sentId === held.sentId ? local : undefined;
    const age = held.atMs === undefined ? 0 : Math.max(0, Date.now() - held.atMs);
    const status =
      held.local && held.status === "pending" && held.atMs === undefined
        ? "waiting"
        : held.status === "accepted"
          ? "sent"
          : held.status === "rejected"
            ? "failed"
            : held.status === "pending" && age < this.timeoutMs && same?.status !== "uncertain"
              ? "sending"
              : "uncertain";
    const failedWrite = status === "failed" ? held.id : undefined;
    const error =
      status === "failed"
        ? held.error || "The message was rejected."
        : status === "uncertain"
          ? (held.local && held.error) || uncertain
          : "";
    const previousFailures = failedWrite
      ? matching
          .filter((row) => row.id !== failedWrite && row.status === "rejected")
          .map((row) => row.id)
      : undefined;
    if (
      same?.status === status &&
      same.error === error &&
      same.unverified === held.unverified &&
      same.durableId === held.id &&
      same.failedWrite === failedWrite &&
      same.previousFailures?.join() === previousFailures?.join()
    )
      return;
    const state: A2uiReplyState = {
      status,
      cardKey,
      durableId: held.id,
      unverified: held.unverified,
      summary: same?.summary || held.text.replace(/^Selected:\s*/, "") || "Answer",
      replyText: held.text,
      sentId: held.sentId,
      error,
      failedWrite,
      previousFailures,
    };
    this.#put(key, state);
    if (status === "sending") this.#watch(key, state, age);
  }
  submit(key: string, summary: string, replyText: string, send?: A2uiSendFn, cardKey = key) {
    if (!send || this.#disposed || this.get(key)) return false;
    this.#send(
      key,
      { summary, replyText, cardKey, sentId: receipt(cardKey), error: "", status: "sending" },
      send,
    );
    return true;
  }
  retry(key: string, send?: A2uiSendFn) {
    const failed = this.get(key);
    if (!send || failed?.status !== "failed") return false;
    // Send immediately. The outbox commits the replacement and removal in
    // one write even if navigation disposes this controller in the meantime.
    this.#send(
      key,
      {
        summary: failed.summary,
        cardKey: failed.cardKey,
        replyText: failed.replyText,
        sentId: receipt(failed.cardKey),
        status: "sending",
        error: "",
      },
      send,
      failed,
    );
    return true;
  }
  edit(key: string, dismiss?: DismissWrite) {
    const failed = this.get(key);
    if (failed?.status !== "failed") return false;
    if (!failed.failedWrite) {
      this.#put(key);
      return true;
    }
    if (!dismiss) return false;
    const waiting: A2uiReplyState = { ...failed, status: "sending", error: "" };
    this.#put(key, waiting);
    this.#watch(key, waiting);
    let removal = dismiss(failed.failedWrite);
    for (const id of failed.previousFailures ?? []) removal = removal.then(() => dismiss(id));
    void removal.then(
      () => {
        if (this.get(key) === waiting) this.#put(key);
      },
      (e) => {
        if (this.get(key) === waiting) this.#put(key, { ...failed, error: String(e) });
      },
    );
    return true;
  }
  #send(key: string, state: A2uiReplyState, send: A2uiSendFn, failed?: A2uiReplyState) {
    const draft = this.#drafts.get(key);
    if (draft) draft.sentId = state.sentId;
    this.#put(key, state);
    void this.#dispatch(key, state, send, failed);
  }
  async #dispatch(key: string, state: A2uiReplyState, send: A2uiSendFn, failed?: A2uiReplyState) {
    try {
      const replace = failed?.failedWrite
        ? [failed.failedWrite, ...(failed.previousFailures ?? [])]
        : undefined;
      const task = send(state.replyText, state.sentId, replace, () => {
        // Queue admission happens synchronously. The queue publishes the
        // actual start time to reconcile, also after a view is remounted.
        if (this.get(key) === state) this.#put(key, { ...state, status: "waiting" });
      });
      if (this.get(key) === state) this.#watch(key, state);
      const result = await task;
      if (result !== "persisted" && this.get(key) === state)
        this.#put(key, { ...state, status: "sent" });
    } catch (e) {
      const current = this.get(key);
      // A timeout changes the state object, but does not supersede this
      // attempt. Once tracked, the queue or Outbox owns the final outcome.
      if (current?.sentId !== state.sentId || current.durableId) return;
      const error = e instanceof Error ? e.message : String(e);
      if (
        failed?.failedWrite &&
        !(e instanceof Uncertain) &&
        !/timed? ?out|uncertain/i.test(error)
      ) {
        this.#put(key, { ...failed, error });
        return;
      }
      this.#put(
        key,
        e instanceof Uncertain || /timed? ?out|uncertain/i.test(error)
          ? { ...state, status: "uncertain", error: uncertain }
          : { ...state, status: "failed", error: error || "Could not deliver reply" },
      );
    }
  }
}
