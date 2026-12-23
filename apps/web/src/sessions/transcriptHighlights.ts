const userText =
  ":is([data-slot=user-message-text], [data-slot=user-message-command], [data-received-body])";
const selector = `${userText}, [data-slot=message-outline-content], [data-slot=agent-turn-steer]`;

// Syntax coloring can split one mention across several text nodes.
function textCursor(content: Element) {
  const walker = document.createTreeWalker(content, NodeFilter.SHOW_TEXT);
  let node = walker.nextNode() as Text;
  let base = 0;
  return (index: number, end = false): [Node, number] => {
    const character = end ? index - 1 : index;
    while (base > character) {
      node = walker.previousNode() as Text;
      base -= node.length;
    }
    while (base + node.length <= character) {
      base += node.length;
      node = walker.nextNode() as Text;
    }
    return [node, index - base];
  };
}

function* mentions(message: Element, pattern: RegExp, only?: number, viewport?: DOMRect) {
  const content =
    message.querySelector("[data-slot=message-outline-content]") ??
    message.querySelector("[data-slot=clamp-content]") ??
    message;
  const text = content.textContent ?? "";
  const cursor = textCursor(content);
  // Locate the visible lines without measuring every hit in a long reply.
  function boundary(edge: "top" | "bottom", y: number) {
    let lo = 0;
    let hi = text.length;
    const probe = new Range();
    while (lo < hi) {
      const mid = Math.floor((lo + hi) / 2);
      probe.setStart(...cursor(mid));
      probe.setEnd(...cursor(mid + 1, true));
      const box = probe.getBoundingClientRect();
      // Collapsed whitespace has no position. Use the nearest laid-out
      // character so the monotonic comparison never uses a zero rectangle.
      if (!box.height) {
        probe.setEnd(...cursor(hi, true));
        const next = Array.from(probe.getClientRects()).find((rect) => rect.height);
        if (next && next[edge] < y) lo = mid + 1;
        else hi = mid;
        continue;
      }
      if (box[edge] < y) lo = mid + 1;
      else hi = mid;
    }
    return lo;
  }
  const clip = viewport && text.length > 1024;
  const start = clip ? boundary("bottom", viewport.top) : 0;
  const stop = clip ? boundary("top", viewport.bottom) : text.length;
  let occurrence = 0;
  for (const match of text.matchAll(pattern)) {
    if (match.index >= stop) break;
    if (match.index + match[0].length <= start) continue;
    if (only !== undefined && occurrence++ !== only) continue;
    const range = new Range();
    range.setStart(...cursor(match.index));
    range.setEnd(...cursor(match.index + match[0].length, true));
    yield range;
    if (only !== undefined) return;
  }
}

// Highlight rendered text without changing the nodes React and the selection own.
export function highlightTranscript(
  root: Element,
  text: string,
  item: string,
  occurrence: number,
  jump: boolean,
) {
  const id = CSS.escape(item);
  const target = root.querySelector(
    `[data-message-id="${id}"] ${userText}, [data-part-id="${id}"]`,
  );
  if (!CSS.highlights) {
    if (jump) target?.scrollIntoView({ block: "center" });
    return { found: !!target, clear: undefined };
  }
  const pattern = new RegExp(text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"), "giu");
  const viewport = root.querySelector("[data-slot=message-scroller-viewport]");
  const selected = target && mentions(target, pattern, occurrence).next().value;
  CSS.highlights.set("mark-current", selected ? new Highlight(selected) : new Highlight());
  if (jump && target) {
    if (selected)
      selected.startContainer.dispatchEvent(
        new CustomEvent("revealmatch", { bubbles: true, detail: { range: selected } }),
      );
    if (viewport && selected) {
      const rect = viewport.getBoundingClientRect();
      viewport.scrollBy({ top: selected.getBoundingClientRect().top - rect.top - rect.height / 2 });
    } else target.scrollIntoView({ block: "center" });
  }

  // Loaded history must not consume the highlight budget for visible replies.
  const visible = new Set<Element>();
  let frame = 0;
  function paint() {
    frame = 0;
    const bounds = viewport?.getBoundingClientRect();
    const marks = new Highlight();
    for (const message of visible) {
      for (const range of mentions(message, pattern, undefined, bounds)) {
        if (
          selected?.startContainer === range.startContainer &&
          selected.startOffset === range.startOffset
        )
          continue;
        marks.add(range);
        if (marks.size >= 2000) break;
      }
      if (marks.size >= 2000) break;
    }
    CSS.highlights.set("mark", marks);
  }
  function schedule() {
    if (!frame) frame = requestAnimationFrame(paint);
  }
  const observer = new IntersectionObserver(
    (entries) => {
      for (const entry of entries) {
        if (entry.isIntersecting) visible.add(entry.target);
        else visible.delete(entry.target);
      }
      schedule();
    },
    { root: viewport },
  );
  for (const message of root.querySelectorAll(selector)) observer.observe(message);
  const resize = new ResizeObserver(schedule);
  if (viewport) resize.observe(viewport);
  viewport?.addEventListener("scroll", schedule);
  return {
    found: !!target,
    clear: () => {
      resize.disconnect();
      observer.takeRecords();
      observer.disconnect();
      viewport?.removeEventListener("scroll", schedule);
      cancelAnimationFrame(frame);
      CSS.highlights.delete("mark");
      CSS.highlights.delete("mark-current");
    },
  };
}
