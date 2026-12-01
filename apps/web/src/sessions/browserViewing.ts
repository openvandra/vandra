// A media connection can outlive its panel. Report whether this viewer is
// actually being looked at so the Node can withhold clipboard contents.
export function watchBrowserViewing(shown: () => boolean, report: (viewing: boolean) => void) {
  let previous: boolean | undefined;
  const refresh = () => {
    const viewing = shown() && document.visibilityState === "visible" && document.hasFocus();
    if (viewing !== previous) {
      previous = viewing;
      report(viewing);
    }
  };
  document.addEventListener("visibilitychange", refresh);
  window.addEventListener("focus", refresh);
  window.addEventListener("blur", refresh);
  refresh();
  return {
    refresh,
    close() {
      document.removeEventListener("visibilitychange", refresh);
      window.removeEventListener("focus", refresh);
      window.removeEventListener("blur", refresh);
    },
  };
}
