import { OptionKind } from "@vandra/app";
import { useEffect, useRef } from "react";

// OPTION_KEYS answer a permission card by what an option does, each by its
// initial: A allows, D denies, S denies and stops the turn.
const OPTION_KEYS: Partial<Record<OptionKind, { key: string; label: string }>> = {
  [OptionKind.ALLOW_ONCE]: { key: "a", label: "A" },
  [OptionKind.REJECT]: { key: "d", label: "D" },
  [OptionKind.REJECT_AND_STOP]: { key: "s", label: "S" },
};

// optionKey is the key that answers with an option of kind, if any.
export function optionKey(kind: OptionKind): { key: string; label: string } | undefined {
  return OPTION_KEYS[kind];
}

// chosenOption is the first option the key answers with, or -1.
export function chosenOption(key: string, kinds: readonly OptionKind[]): number {
  const k = key.toLowerCase();
  return kinds.findIndex((kind) => OPTION_KEYS[kind]?.key === k);
}

// forCard says whether a key pressed with focus at target is the request
// card's: not while typing, not with a modifier, not in a dialog or a
// menu. Focus on the card, where it moves when the card shows, keeps its
// keys; a part of it that answers a key itself has prevented it already.
export function forCard(
  event: Pick<KeyboardEvent, "key" | "metaKey" | "ctrlKey" | "altKey" | "repeat" | "isComposing">,
  target: Element | null,
  card: Element | null,
): boolean {
  if (event.metaKey || event.ctrlKey || event.altKey || event.repeat || event.isComposing)
    return false;
  if (!target || !card) return false;
  if (target.closest("input, textarea, select, [contenteditable]:not([contenteditable=false])"))
    return false;
  return !target.closest("[role=dialog], [role=alertdialog], [role=menu], [role=listbox]");
}

// useCardKeys hears the keys pressed anywhere on the page while the card
// shows, those forCard gives it; onKey returns whether it took the key.
export function useCardKeys(
  card: React.RefObject<Element | null>,
  onKey: (event: KeyboardEvent) => boolean,
) {
  const latest = useRef(onKey);
  latest.current = onKey;
  useEffect(() => {
    const listen = (event: KeyboardEvent) => {
      // Not a key the card passed on to a part of itself.
      if (event.defaultPrevented || !event.isTrusted) return;
      const target = event.target instanceof Element ? event.target : document.activeElement;
      if (forCard(event, target, card.current) && latest.current(event)) event.preventDefault();
    };
    document.addEventListener("keydown", listen);
    return () => document.removeEventListener("keydown", listen);
  }, [card]);
}
