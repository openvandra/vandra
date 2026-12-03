import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { useEffect, useRef } from "react";
import { terminalTheme } from "./terminalTheme.ts";

export function TerminalSurface({
  scrollback,
  maxCols,
  maxRows,
  onReady,
}: {
  scrollback: number;
  maxCols: number;
  maxRows: number;
  onReady: (terminal: Terminal) => () => void;
}) {
  const host = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!host.current) return;
    const element = host.current;
    const style = getComputedStyle(element);
    const fontSize = parseFloat(style.fontSize);
    const terminal = new Terminal({
      scrollback,
      disableStdin: true,
      theme: terminalTheme(element),
      fontFamily: style.fontFamily,
      fontSize,
      lineHeight: parseFloat(style.lineHeight) / fontSize,
      minimumContrastRatio: 4.5,
      cursorStyle: "bar",
    });
    const themeChanges = new MutationObserver(() => {
      terminal.options.theme = terminalTheme(element);
    });
    themeChanges.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["class"],
    });
    const fit = new FitAddon();
    terminal.loadAddon(fit);
    terminal.open(element);
    const resize = () => {
      if (!element.clientWidth || !element.clientHeight) return;
      const size = fit.proposeDimensions();
      if (size) terminal.resize(Math.min(maxCols, size.cols), Math.min(maxRows, size.rows));
    };
    resize();
    const observer = new ResizeObserver(resize);
    observer.observe(element);
    const detach = onReady(terminal);
    return () => {
      observer.disconnect();
      themeChanges.disconnect();
      detach();
      terminal.dispose();
    };
  }, [scrollback, maxCols, maxRows, onReady]);
  return (
    <div className="h-full min-w-0 bg-secondary p-4 dark:bg-sidebar">
      <div ref={host} className="h-full bg-inherit font-mono text-2sm" />
    </div>
  );
}
