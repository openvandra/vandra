// The page's state as a line for a log, which the macOS and iOS apps write
// when asked: it tells a page with nothing to show from one that shows
// nothing.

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
    text: inView.reduce((n, i) => n + (i.textContent ?? "").length, 0),
  };
}

// box is where element is in the window, in whole pixels.
function box(element: Element) {
  const r = element.getBoundingClientRect();
  return [r.left, r.top, r.width, r.height].map(Math.round);
}

// docks is how each composer's place at the main area's foot stands: where
// it is, whether it is drawn, what holds its place (the composer, or a
// request in its stead), and what is on top at its middle, to tell one
// gone from one laid out but covered or not drawn.
function docks() {
  return [...document.querySelectorAll<HTMLElement>("[data-slot=agent-app-dock]")].map((d) => {
    const style = getComputedStyle(d);
    const r = d.getBoundingClientRect();
    const top = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
    const composer = d.querySelector("[data-slot=composer]");
    return {
      box: box(d),
      display: style.display,
      visibility: style.visibility,
      opacity: style.opacity,
      visible: d.checkVisibility({ opacityProperty: true, visibilityProperty: true }),
      takeover: d.querySelector("[data-slot=composer-takeover]")?.getAttribute("data-state"),
      composer: composer && {
        box: box(composer),
        visible: composer.checkVisibility({ opacityProperty: true, visibilityProperty: true }),
      },
      onTop:
        top === null
          ? null
          : d.contains(top)
            ? "dock"
            : (top.closest("[data-slot]")?.getAttribute("data-slot") ?? top.tagName),
    };
  });
}

// Not in tests run without a window.
if (typeof window !== "undefined")
  window.vandraPageState = () =>
    JSON.stringify(
      {
        route: location.hash,
        visible: document.visibilityState,
        scroller: scroller(),
        docks: docks(),
        ...Object.fromEntries([...parts].map(([k, f]) => [k, f()])),
      },
      (_, v) => (typeof v === "bigint" ? String(v) : v),
    );
