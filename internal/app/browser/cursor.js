let cursor = "";
let point = null;
const reportCursor = () => {
  if (!point) return;
  let el = document.elementFromPoint(point.x, point.y);
  while (el?.shadowRoot) {
    const child = el.shadowRoot.elementFromPoint(point.x, point.y);
    if (!child || child === el) break;
    el = child;
  }
  let c = el ? getComputedStyle(el).cursor : "default";
  if (c === "auto") c = editable(el) ? "text" : el?.closest("a[href]") ? "pointer" : "default";
  // A remote URL must not be fetched by the viewer from its own network.
  // Embedded images are portable; other custom cursors use their fallback.
  if (c.includes("url(")) {
    const portable =
      /^url\("data:image\/(png|gif|webp|x-icon|vnd\.microsoft\.icon);base64,[A-Za-z0-9+/=]+"\)( \d+ \d+)?, [a-z-]+$/;
    if (c.length > 64 * 1024 || !portable.test(c)) c = c.slice(c.lastIndexOf(",") + 1).trim();
  }
  if (c !== cursor) {
    cursor = c;
    tell({ t: "cursor", c });
  }
};
let scheduled = false;
const scheduleCursor = () => {
  if (scheduled) return;
  scheduled = true;
  requestIdleCallback(
    () => {
      scheduled = false;
      reportCursor();
    },
    { timeout: 100 },
  );
};
for (const type of ["mousemove", "mousedown", "mouseup"]) {
  addEventListener(
    type,
    (e) => {
      point = { x: e.clientX, y: e.clientY };
      scheduleCursor();
    },
    true,
  );
}
// Hover styles, scrolling, animations and DOM replacement can change the
// cursor without another move. Sampling also bounds mutation-heavy pages.
// Read styles after rendering, after page input handlers and active-state
// changes, rather than forcing layout inside input dispatch or before paint.
setInterval(scheduleCursor, 100);
