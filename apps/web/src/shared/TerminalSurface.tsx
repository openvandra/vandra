import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { useCallback, useEffect, useRef, useState } from "react";
import { TerminalKeyBar } from "./TerminalKeyBar.tsx";
import { modifiedText, terminalKey } from "./terminalKeys.ts";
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
  onReady: (terminal: Terminal, onInput: Terminal["onData"]) => () => void;
}) {
  const host = useRef<HTMLDivElement>(null);
  const surface = useRef<HTMLDivElement>(null);
  const current = useRef<Terminal>(null);
  const pending = useRef(0);
  const [pressed, setPressed] = useState(0);
  const setModifiers = useCallback((value: number) => {
    pending.current = value;
    setPressed(value);
  }, []);
  useEffect(() => {
    if (!host.current || !surface.current) return;
    const frame = surface.current;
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
    current.current = terminal;
    const viewport = window.visualViewport;
    const resize = () => {
      const visibleBottom =
        viewport && viewport.scale === 1
          ? viewport.offsetTop + viewport.height
          : window.innerHeight;
      const bounds = frame.getBoundingClientRect();
      frame.style.maxHeight =
        visibleBottom < window.innerHeight && bounds.top < visibleBottom
          ? `${Math.max(0, visibleBottom - bounds.top)}px`
          : "";
      if (!element.clientWidth || !element.clientHeight) return;
      const size = fit.proposeDimensions();
      if (size) terminal.resize(Math.min(maxCols, size.cols), Math.min(maxRows, size.rows));
    };
    resize();
    const observer = new ResizeObserver(resize);
    observer.observe(element);
    viewport?.addEventListener("resize", resize);
    viewport?.addEventListener("scroll", resize);
    setModifiers(0);
    const detach = onReady(terminal, (listen) =>
      terminal.onData((data) => {
        const mods = pending.current;
        // xterm routes device replies through onData as well as keystrokes.
        if (
          mods &&
          (data.length === 1 || !data.startsWith("\x1b") || data.startsWith("\x1b[200~"))
        ) {
          setModifiers(0);
          listen(modifiedText(data, mods));
          return;
        }
        listen(data);
      }),
    );
    return () => {
      current.current = null;
      viewport?.removeEventListener("resize", resize);
      viewport?.removeEventListener("scroll", resize);
      observer.disconnect();
      themeChanges.disconnect();
      detach();
      terminal.dispose();
    };
  }, [scrollback, maxCols, maxRows, onReady, setModifiers]);
  return (
    <div ref={surface} className="flex h-full min-w-0 flex-col bg-secondary dark:bg-sidebar">
      <div className="min-h-0 flex-1 bg-inherit p-4 max-sm:p-2">
        <div ref={host} className="h-full bg-inherit font-mono text-2sm" />
      </div>
      <TerminalKeyBar
        pressed={pressed}
        toggle={(mask) => {
          setModifiers(pending.current ^ mask);
          current.current?.focus();
        }}
        send={(key) => {
          const terminal = current.current;
          if (!terminal || terminal.options.disableStdin) return;
          const bytes = terminalKey(key, pending.current, terminal.modes.applicationCursorKeysMode);
          setModifiers(0);
          terminal.focus();
          terminal.input(bytes, true);
        }}
      />
    </div>
  );
}
