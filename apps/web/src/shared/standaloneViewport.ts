export function standaloneHeight(
  height: number,
  viewport: Pick<VisualViewport, "height" | "scale"> | null,
): number | undefined {
  // Account for the keyboard without resizing the workspace on pinch zoom.
  const visible = viewport ? Math.min(height, viewport.height * viewport.scale) : height;
  // A suspended window can report zero. Leave sizing to the CSS viewport then.
  return visible > 0 && Number.isFinite(visible) ? visible : undefined;
}

export function followStandaloneViewport() {
  if (
    !CSS.supports("-webkit-touch-callout", "none") ||
    !matchMedia("(display-mode: standalone) and (any-pointer: coarse)").matches
  ) {
    return;
  }

  const viewport = window.visualViewport;
  const resize = () => {
    const visible = standaloneHeight(window.innerHeight, viewport);
    const style = document.documentElement.style;
    if (visible === undefined) style.removeProperty("--app-viewport-height");
    else style.setProperty("--app-viewport-height", `${visible}px`);
  };
  resize();
  window.addEventListener("resize", resize);
  window.addEventListener("pageshow", resize);
  document.addEventListener("visibilitychange", resize);
  viewport?.addEventListener("resize", resize);
  viewport?.addEventListener("scroll", resize);
}
