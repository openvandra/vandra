import { afterEach, expect, it, vi } from "vitest";
import { watchBrowserViewing } from "./browserViewing.ts";

afterEach(() => vi.unstubAllGlobals());

it("reports panel, document visibility and focus changes on a media connection", () => {
  let shown = false;
  let focused = true;
  const page = Object.assign(new EventTarget(), {
    visibilityState: "visible",
    hasFocus: () => focused,
  });
  const host = new EventTarget();
  vi.stubGlobal("document", page);
  vi.stubGlobal("window", host);
  const report = vi.fn();
  const watching = watchBrowserViewing(() => shown, report);
  expect(report.mock.calls).toEqual([[false]]);
  shown = true;
  watching.refresh();
  focused = false;
  host.dispatchEvent(new Event("blur"));
  focused = true;
  host.dispatchEvent(new Event("focus"));
  page.visibilityState = "hidden";
  page.dispatchEvent(new Event("visibilitychange"));
  // Focus alone cannot expose clipboard data to a hidden document.
  host.dispatchEvent(new Event("focus"));
  page.visibilityState = "visible";
  page.dispatchEvent(new Event("visibilitychange"));
  shown = false;
  watching.refresh();
  expect(report.mock.calls).toEqual([[false], [true], [false], [true], [false], [true], [false]]);
  watching.close();
  shown = true;
  host.dispatchEvent(new Event("focus"));
  page.dispatchEvent(new Event("visibilitychange"));
  expect(report).toHaveBeenCalledTimes(7);
});
