// How the agent's pages are called out while the panel is closed: a
// small window over the conversation, with a mouse; on a touch-first
// screen (a phone, a tablet, an unfolded foldable), where it would sit
// under the finger and cover the conversation, a count on the panel's
// button, which marks one asking the reader (a dialog, a select) as the
// window does. Null with none to call out. pages: whether each asks.
export type PagesCallout =
  | { kind: "window" }
  | { kind: "count"; count: number; attention: boolean }
  | null;

export function pagesCallout(
  touchFirst: boolean,
  pages: readonly boolean[] | undefined,
): PagesCallout {
  if (!pages || pages.length === 0) return null;
  if (!touchFirst) return { kind: "window" };
  return { kind: "count", count: pages.length, attention: pages.some(Boolean) };
}
