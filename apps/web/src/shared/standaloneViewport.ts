export function followStandaloneViewport() {
  if (
    !CSS.supports("-webkit-touch-callout", "none") ||
    !matchMedia("(display-mode: standalone) and (any-pointer: coarse)").matches
  ) {
    return;
  }

  const viewport = window.visualViewport;
  const resize = () => {
    const height = window.innerHeight;
    // Account for the keyboard without resizing the workspace on pinch zoom.
    const visible = viewport ? Math.min(height, viewport.height * viewport.scale) : height;
    document.documentElement.style.setProperty("--app-viewport-height", `${visible}px`);
  };
  resize();
  window.addEventListener("resize", resize);
  window.addEventListener("pageshow", resize);
  viewport?.addEventListener("resize", resize);
  viewport?.addEventListener("scroll", resize);
}
