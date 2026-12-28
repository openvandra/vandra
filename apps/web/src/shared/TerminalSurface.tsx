import { FitAddon } from "@xterm/addon-fit";
import { type IDisposable, Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { useCallback, useEffect, useRef, useState } from "react";
import { TerminalKeyBar } from "./TerminalKeyBar.tsx";
import { fontFamily, symbolsFamily, terminalFont } from "./terminalFont.ts";
import { modifiedText, terminalKey } from "./terminalKeys.ts";
import {
  clampCellPixels,
  clipboardFiles,
  cssColorToHex,
  isTerminalAutoReply,
  type TerminalDisplayFacts,
} from "./terminalProtocol.ts";
import { terminalTheme } from "./terminalTheme.ts";

export type TerminalInputHandler = (
  listener: (data: string, automatic: boolean) => void,
) => IDisposable;

function resolveDisplayFacts(element: HTMLElement, terminal: Terminal): TerminalDisplayFacts {
  const style = getComputedStyle(element);
  const fg = cssColorToHex(style.color);
  const bg = cssColorToHex(style.backgroundColor);
  const screen = element.querySelector<HTMLElement>(".xterm-screen");
  const rect = screen?.getBoundingClientRect();
  const { cellWidth, cellHeight } =
    rect && terminal.cols > 0 && terminal.rows > 0
      ? clampCellPixels(rect.width / terminal.cols, rect.height / terminal.rows)
      : { cellWidth: 0, cellHeight: 0 };
  return {
    fg,
    bg,
    cursor: fg,
    cellWidth,
    cellHeight,
  };
}

function sameDisplay(a: TerminalDisplayFacts | null, b: TerminalDisplayFacts): boolean {
  return (
    a !== null &&
    a.fg === b.fg &&
    a.bg === b.bg &&
    a.cursor === b.cursor &&
    a.cellWidth === b.cellWidth &&
    a.cellHeight === b.cellHeight
  );
}

export function TerminalSurface({
  scrollback,
  maxCols,
  maxRows,
  lockedSize = null,
  strictLock = false,
  onUnlockSize,
  onReady,
  onDisplayChange,
  onPasteFiles,
}: {
  scrollback: number;
  maxCols: number;
  maxRows: number;
  lockedSize?: { cols: number; rows: number } | null;
  strictLock?: boolean;
  onUnlockSize?: () => void;
  onReady: (
    terminal: Terminal,
    onInput: TerminalInputHandler,
    getDisplay: () => TerminalDisplayFacts,
  ) => () => void;
  onDisplayChange?: (display: TerminalDisplayFacts) => void;
  onPasteFiles?: ((files: File[]) => void) | undefined;
}) {
  const host = useRef<HTMLDivElement>(null);
  const surface = useRef<HTMLDivElement>(null);
  const current = useRef<Terminal>(null);
  const pending = useRef(0);
  const lockedRef = useRef(lockedSize);
  lockedRef.current = lockedSize;
  const strictLockRef = useRef(strictLock);
  strictLockRef.current = strictLock;
  const onUnlockSizeRef = useRef(onUnlockSize);
  onUnlockSizeRef.current = onUnlockSize;
  const onDisplayChangeRef = useRef(onDisplayChange);
  onDisplayChangeRef.current = onDisplayChange;
  const onPasteFilesRef = useRef(onPasteFiles);
  onPasteFilesRef.current = onPasteFiles;
  const userInputDepth = useRef(0);
  const [pressed, setPressed] = useState(0);
  const setModifiers = useCallback((value: number) => {
    pending.current = value;
    setPressed(value);
  }, []);
  useEffect(() => {
    const terminal = current.current;
    if (!terminal || !lockedSize) return;
    const cols = Math.max(1, Math.min(maxCols, lockedSize.cols));
    const rows = Math.max(1, Math.min(maxRows, lockedSize.rows));
    if (terminal.cols !== cols || terminal.rows !== rows) {
      terminal.resize(cols, rows);
    }
  }, [lockedSize, maxCols, maxRows]);
  useEffect(() => {
    if (!host.current || !surface.current) return;
    const frame = surface.current;
    const element = host.current;
    const style = getComputedStyle(element);
    const fontSize = parseFloat(style.fontSize);
    const chosen = terminalFont.get();
    const terminal = new Terminal({
      scrollback,
      disableStdin: true,
      theme: terminalTheme(element),
      fontFamily: style.fontFamily,
      fontSize: chosen.size ?? fontSize,
      lineHeight: parseFloat(style.lineHeight) / fontSize,
      minimumContrastRatio: 4.5,
      cursorStyle: "bar",
    });
    let lastDisplay: TerminalDisplayFacts | null = null;
    const reportDisplay = () => {
      const next = resolveDisplayFacts(element, terminal);
      if (sameDisplay(lastDisplay, next)) return;
      lastDisplay = next;
      onDisplayChangeRef.current?.(next);
    };
    const themeChanges = new MutationObserver(() => {
      terminal.options.theme = terminalTheme(element);
      reportDisplay();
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
    let lastWidth = 0;
    let lastHeight = 0;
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
      const containerChanged =
        lastWidth !== 0 &&
        (element.clientWidth !== lastWidth || element.clientHeight !== lastHeight);
      lastWidth = element.clientWidth;
      lastHeight = element.clientHeight;
      const locked = lockedRef.current;
      if (locked) {
        if (!strictLockRef.current && containerChanged) {
          lockedRef.current = null;
          onUnlockSizeRef.current?.();
        } else {
          const cols = Math.max(1, Math.min(maxCols, locked.cols));
          const rows = Math.max(1, Math.min(maxRows, locked.rows));
          if (terminal.cols !== cols || terminal.rows !== rows) terminal.resize(cols, rows);
          reportDisplay();
          return;
        }
      }
      const size = fit.proposeDimensions();
      if (size) terminal.resize(Math.min(maxCols, size.cols), Math.min(maxRows, size.rows));
      reportDisplay();
    };
    resize();
    // Track synchronous user DOM input events so emulator query replies
    // (DA1/DA2, DSR, OSC 10/11, mode 2048) fired during terminal.write()
    // can be tagged as automatic without misclassifying pasted escape text.
    const userEvents = [
      "keydown",
      "keypress",
      "input",
      "paste",
      "mousedown",
      "mouseup",
      "mousemove",
      "wheel",
      "touchstart",
    ] as const;
    let clearUserTimer: ReturnType<typeof setTimeout> | null = null;
    const enterUserEvent = () => {
      userInputDepth.current++;
      // Reset on the next macrotask so the flag stays elevated across all
      // listeners of this DOM event dispatch (including paste/keydown even
      // when xterm calls stopPropagation()), then clears before async replies.
      if (clearUserTimer === null) {
        clearUserTimer = setTimeout(() => {
          clearUserTimer = null;
          userInputDepth.current = 0;
        }, 0);
      }
    };
    for (const type of userEvents) {
      element.addEventListener(type, enterUserEvent, true);
    }
    const onPasteCapture = (e: ClipboardEvent) => {
      const handler = onPasteFilesRef.current;
      if (!handler) return;
      const files = clipboardFiles(e.clipboardData);
      if (files.length === 0) return;
      e.preventDefault();
      e.stopPropagation();
      handler(files);
    };
    const onDragOver = (e: DragEvent) => {
      if (!onPasteFilesRef.current) return;
      if (e.dataTransfer?.types.includes("Files")) e.preventDefault();
    };
    const onDrop = (e: DragEvent) => {
      const handler = onPasteFilesRef.current;
      if (!handler) return;
      const files = clipboardFiles(e.dataTransfer);
      if (files.length === 0) return;
      e.preventDefault();
      e.stopPropagation();
      handler(files);
    };
    frame.addEventListener("paste", onPasteCapture, true);
    frame.addEventListener("dragover", onDragOver);
    frame.addEventListener("drop", onDrop);
    // A font is used once it has loaded, so that xterm measures its cells
    // in it, and in place, the shell staying attached; the icons' font as
    // well, once (it downloads only for a terminal). The newest choice wins.
    let fonts = 0;
    const applyFont = async () => {
      const turn = ++fonts;
      const choice = terminalFont.get();
      const family = fontFamily(choice, style.fontFamily);
      const load = async (font: string, text?: string) => document.fonts.load(font, text);
      await Promise.allSettled([
        load(`1em "${symbolsFamily}"`, "\ue0a0"),
        choice.family && load(`1em "${choice.family}"`),
      ]);
      if (turn !== fonts || current.current !== terminal) return;
      terminal.options.fontFamily = family;
      terminal.options.fontSize = choice.size ?? fontSize;
      resize();
    };
    void applyFont();
    const unwatchFont = terminalFont.subscribe(() => void applyFont());
    const observer = new ResizeObserver(resize);
    observer.observe(element);
    viewport?.addEventListener("resize", resize);
    viewport?.addEventListener("scroll", resize);
    setModifiers(0);
    const getDisplay = () => {
      const next = resolveDisplayFacts(element, terminal);
      lastDisplay = next;
      return next;
    };
    const detach = onReady(
      terminal,
      (listen) =>
        terminal.onData((data) => {
          const automatic = userInputDepth.current === 0 && isTerminalAutoReply(data);
          const mods = pending.current;
          // xterm routes device replies through onData as well as keystrokes.
          if (
            !automatic &&
            mods &&
            (data.length === 1 || !data.startsWith("\x1b") || data.startsWith("\x1b[200~"))
          ) {
            setModifiers(0);
            listen(modifiedText(data, mods), false);
            return;
          }
          listen(data, automatic);
        }),
      getDisplay,
    );
    return () => {
      current.current = null;
      frame.removeEventListener("paste", onPasteCapture, true);
      frame.removeEventListener("dragover", onDragOver);
      frame.removeEventListener("drop", onDrop);
      for (const type of userEvents) {
        element.removeEventListener(type, enterUserEvent, true);
      }
      if (clearUserTimer !== null) {
        clearTimeout(clearUserTimer);
        clearUserTimer = null;
      }
      userInputDepth.current = 0;
      unwatchFont();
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
      <div
        className={`min-h-0 flex-1 bg-inherit p-4 max-sm:p-2 ${lockedSize ? "overflow-x-auto" : ""}`}
      >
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
          userInputDepth.current++;
          try {
            terminal.input(bytes, true);
          } finally {
            userInputDepth.current = Math.max(0, userInputDepth.current - 1);
          }
        }}
      />
    </div>
  );
}
