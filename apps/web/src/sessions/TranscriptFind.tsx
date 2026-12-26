import { ArrowDown01Icon, ArrowUp01Icon, Cancel01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import type { Item, TranscriptMatch } from "@vandra/app";
import { useEffect, useRef, useState } from "react";
import { agentTurnFolds } from "@/components/agent-turn";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useMessageScroller, useMessageScrollerRelease } from "@/components/ui/message-scroller";
import { useSetFold } from "@/hooks/use-fold";
import { t } from "../shared/messages.ts";
import { followMatches } from "./followMatches.ts";
import { navigate, useRoute } from "./route.ts";
import { parts } from "./TurnView.tsx";
import { highlightTranscript } from "./transcriptHighlights.ts";
import { messageRow, type Row } from "./turns.ts";

type Props = {
  rows: Row[];
  container: React.RefObject<HTMLDivElement | null>;
  client: Pick<Remote, "query">;
  session: string;
  base: bigint;
  head: bigint;
  live: Item[];
  epoch: Uint8Array;
  loading: boolean;
  loadEarlier: () => void;
};

export function TranscriptFind(props: Props) {
  const route = useRoute();
  const initial =
    route.kind === "conversation" && route.id === props.session ? route.find : undefined;
  const item = route.kind === "conversation" ? (route.findItem ?? "") : "";
  const [open, setOpen] = useState(false);
  const container = props.container;
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => {
    function key(e: KeyboardEvent) {
      if (
        e.defaultPrevented ||
        e.isComposing ||
        !(e.target instanceof Node) ||
        (e.target !== document.body && !container.current?.contains(e.target)) ||
        !(e.metaKey || e.ctrlKey) ||
        e.altKey ||
        e.shiftKey ||
        e.key.toLowerCase() !== "f" ||
        document.querySelector(
          '[role="dialog"], [role="alertdialog"], dialog[open], [data-phone-sheet][data-open]',
        )
      )
        return;
      e.preventDefault();
      if (initial === undefined) setOpen(true);
      input.current?.focus();
      input.current?.select();
    }
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  }, [container, initial]);
  if (!open && initial === undefined) return null;
  return (
    <FindBar
      key={JSON.stringify([props.session, initial, item])}
      {...props}
      item={item}
      input={input}
      initial={initial ?? ""}
      close={() => {
        setOpen(false);
        if (initial !== undefined && route.kind === "conversation") {
          navigate(
            { kind: "conversation", id: route.id, ...(route.node ? { node: route.node } : {}) },
            true,
          );
        }
      }}
    />
  );
}

function FindBar({
  client,
  rows,
  container,
  session,
  base,
  head,
  live,
  epoch,
  loading,
  loadEarlier,
  input,
  initial,
  item,
  close,
}: Props & {
  input: React.RefObject<HTMLInputElement | null>;
  initial: string;
  item: string;
  close: () => void;
}) {
  const [value, setValue] = useState(initial);
  const text = value.trim();
  // A search link opens the snippet until the reader navigates or edits.
  const [target, setTarget] = useState({ item, index: 0n });
  // Count repeated key presses even while the Node is still searching.
  const position = useRef(0n);
  const [result, setResult] = useState<TranscriptMatch>();
  const following = useRef<ReturnType<typeof followMatches> | undefined>(undefined);
  const [failed, setFailed] = useState(false);
  const last = useRef("");
  const setFold = useSetFold();
  const { scrollToMessage } = useMessageScroller();
  const release = useMessageScrollerRelease();
  useEffect(() => {
    input.current?.focus();
    input.current?.select();
  }, [input]);
  useEffect(() => {
    if (!text || !epoch.length) return;
    if (new TextEncoder().encode(text).length > 256) {
      setFailed(true);
      return;
    }
    let firstReply = true;
    const search = followMatches(
      client,
      {
        session,
        text,
        ...target,
      },
      (match) => {
        setFailed(!match);
        if (match?.total && !match.item && target.index > 0n) {
          setTarget({ index: 0n, item: "" });
          return;
        }
        // Navigating to the only match should reveal it again after scrolling
        // away. Background refreshes of that match must leave the reader alone.
        if (firstReply) last.current = "";
        firstReply = false;
        position.current = match?.index ?? 0n;
        setResult(match);
      },
    );
    following.current = search;
    return () => {
      search.close();
      following.current = undefined;
    };
  }, [client, session, text, target, epoch]);
  // biome-ignore lint/correctness/useExhaustiveDependencies: a new head or live snapshot invalidates the count.
  useEffect(() => following.current?.refresh(), [head, live]);
  const requested = useRef<bigint | undefined>(undefined);
  // biome-ignore lint/correctness/useExhaustiveDependencies: new head and live items change the nodes to observe.
  useEffect(() => {
    if (
      !result?.item ||
      !text ||
      result.epoch.length !== epoch.length ||
      !epoch.every((v, i) => v === result.epoch[i])
    )
      return;
    if (result.offset < base) {
      if (!loading && requested.current !== base) {
        requested.current = base;
        loadEarlier();
      }
      return;
    }
    const root = container.current;
    if (!root) return;
    const { item, occurrence } = result;
    const key = JSON.stringify([text, item, occurrence]);
    const jump = key !== last.current;
    if (jump) {
      const row = messageRow(rows, item);
      if (!row) return;
      // A distant row is an empty box until it scrolls into view. Only
      // then can the highlighter locate the words inside it.
      const id = row.kind === "turn" ? row.id : row.entry.id;
      if (root.querySelector(`[data-message-id="${CSS.escape(id)}"][data-windowed]`))
        scrollToMessage(id, { align: "center" });
      if (row.kind === "turn") {
        const turn = {
          id: row.id,
          status: row.state,
          parts: parts(
            row.entries,
            row.state === "running",
            row.state === "stopped" || row.state === "error",
            new Set(),
          ),
        };
        for (const fold of agentTurnFolds(turn, item)) setFold(fold, true);
      }
    }
    // Let the scroller settle after prepending a page or expanding a message.
    let clear: (() => void) | undefined;
    let frame = 0;
    const retry = new MutationObserver(schedule);
    function schedule() {
      if (frame) return;
      frame = requestAnimationFrame(() => {
        frame = 0;
        clear?.();
        const clamp =
          jump &&
          root!.querySelector(
            `[data-message-id="${CSS.escape(item)}"] [data-slot=user-message-text] [data-clamped]`,
          );
        if (clamp) {
          retry.observe(clamp, { attributeFilter: ["data-clamped"] });
          setFold(`${item}:clamp`, true);
          return;
        }
        const marks = highlightTranscript(root!, text, item, occurrence, jump);
        clear = marks.clear;
        if (marks.found) {
          if (jump) release();
          last.current = key;
          retry.disconnect();
        } else retry.observe(root!, { childList: true, subtree: true });
      });
    }
    schedule();
    return () => {
      retry.disconnect();
      cancelAnimationFrame(frame);
      clear?.();
    };
  }, [
    result,
    base,
    epoch,
    loading,
    loadEarlier,
    container,
    rows,
    text,
    setFold,
    head,
    live,
    scrollToMessage,
    release,
  ]);
  const total = result?.total ?? 0n;
  const move = (step: bigint) => {
    requested.current = undefined;
    if (!total) return;
    position.current = (position.current + step + total) % total;
    setTarget({ index: position.current, item: "" });
  };
  return (
    <div
      role="toolbar"
      aria-label={t("find.label")}
      className="flex items-center gap-1 px-3 py-1"
      onKeyDown={(e) => {
        if (e.nativeEvent.isComposing) return;
        if (e.key === "Escape") {
          e.preventDefault();
          e.stopPropagation();
          close();
        }
        if (e.key === "Enter" && e.target === input.current) {
          e.preventDefault();
          move(e.shiftKey ? -1n : 1n);
        }
      }}
    >
      <Input
        ref={input}
        size="sm"
        value={value}
        type="search"
        placeholder={t("find.label")}
        aria-label={t("find.label")}
        onChange={(e) => {
          setValue(e.target.value);
          if (e.target.value.trim() === text) return;
          requested.current = undefined;
          setResult(undefined);
          setTarget({ index: 0n, item: "" });
          setFailed(false);
          last.current = "";
        }}
      />
      <span role="status" className="shrink-0 text-xs text-muted-foreground">
        {failed
          ? t("find.failed")
          : result
            ? total
              ? `${result.index + 1n} / ${total}`
              : t("find.none")
            : ""}
      </span>
      <Button
        variant="ghost"
        size="icon-sm"
        aria-label={t("find.previous")}
        disabled={!total}
        onClick={() => move(-1n)}
      >
        <HugeiconsIcon icon={ArrowUp01Icon} strokeWidth={2} />
      </Button>
      <Button
        variant="ghost"
        size="icon-sm"
        aria-label={t("find.next")}
        disabled={!total}
        onClick={() => move(1n)}
      >
        <HugeiconsIcon icon={ArrowDown01Icon} strokeWidth={2} />
      </Button>
      <Button variant="ghost" size="icon-sm" aria-label={t("find.close")} onClick={close}>
        <HugeiconsIcon icon={Cancel01Icon} strokeWidth={2} />
      </Button>
    </div>
  );
}
