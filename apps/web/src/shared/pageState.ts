// The page's state as a line for a log, which the macOS app writes when
// asked: it tells a page with nothing to show from one that shows nothing.

declare global {
  interface Window {
    vandraPageState?: () => string;
  }
}

const parts = new Map<string, () => unknown>();

// describePage adds what part shows to the page's state until the returned
// function is called.
export function describePage(part: string, state: () => unknown): () => void {
  parts.set(part, state);
  return () => {
    if (parts.get(part) === state) parts.delete(part);
  };
}

// scroller is how a message scroller stands: its messages, those in view,
// and how many of those the browser has yet to render.
function scroller() {
  const v = document.querySelector("[data-slot=message-scroller-viewport]");
  if (!v) return undefined;
  const r = v.getBoundingClientRect();
  const items = [...v.querySelectorAll<HTMLElement>("[data-slot=message-scroller-item]")];
  const inView = items.filter((i) => {
    const q = i.getBoundingClientRect();
    return q.bottom > r.top && q.top < r.bottom;
  });
  return {
    top: Math.round(v.scrollTop),
    height: v.scrollHeight,
    viewHeight: v.clientHeight,
    items: items.length,
    inView: inView.length,
    unrendered: inView.filter((i) => !i.checkVisibility({ contentVisibilityAuto: true })).length,
    text: inView.reduce((n, i) => n + i.innerText.length, 0),
  };
}

// Not in tests run without a window.
if (typeof window !== "undefined")
  window.vandraPageState = () =>
    JSON.stringify(
      {
        route: location.hash,
        visible: document.visibilityState,
        scroller: scroller(),
        ...Object.fromEntries([...parts].map(([k, f]) => [k, f()])),
      },
      (_, v) => (typeof v === "bigint" ? String(v) : v),
    );
