import { CommandLineIcon, EyeIcon, PlayIcon, StopIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { openWorkspaceTerminal } from "@vandra/app";
import type { Terminal } from "@xterm/xterm";
import { useCallback, useRef, useState } from "react";
import { StatusMark } from "@/components/status-mark";
import { toast } from "@/components/ui/toast";
import { ViewerStatusBar, ViewerStatusButton, ViewerStatusText } from "@/components/viewer";
import { useTouchFirst } from "@/hooks/use-touch-first";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { type TerminalInputHandler, TerminalSurface } from "../shared/TerminalSurface.tsx";
import {
  isFocusReport,
  TERMINAL_DEFAULT_SCROLLBACK,
  TERMINAL_MAX_DIMENSION,
  TERMINAL_MAX_INPUT_BYTES,
  TERMINAL_MAX_PENDING_INPUTS,
  TERMINAL_MAX_PUT_BYTES,
  TERMINAL_MAX_PUT_FILES,
  TERMINAL_NATIVE_MAX_COLS,
  TERMINAL_NATIVE_MAX_ROWS,
  type TerminalDisplayFacts,
  terminalExitStatus,
  terminalPutName,
} from "../shared/terminalProtocol.ts";

type Connection = Awaited<ReturnType<typeof openWorkspaceTerminal>>;

export type TerminalConnectOptions = {
  cols: number;
  rows: number;
  observe: boolean;
  history: number;
  resumed: boolean;
  display: TerminalDisplayFacts;
};

export default function SessionTerminal({
  connect,
  onScreen,
  native = false,
  keepScrollback = false,
  initialSize = false,
  canObserve = false,
}: {
  connect: (opts: TerminalConnectOptions) => Promise<Connection>;
  native?: boolean;
  keepScrollback?: boolean;
  initialSize?: boolean;
  canObserve?: boolean;
  onScreen?: (screen: Awaited<ReturnType<Connection["next"]>>) => void;
}) {
  const [retry, setRetry] = useState(0);
  const [resumed, setResumed] = useState(false);
  const [observe, setObserve] = useState(false);
  const [lockedSize, setLockedSize] = useState<{ cols: number; rows: number } | null>(null);
  const touchFirst = useTouchFirst();
  const hidden = useMasking();
  const [state, setState] = useState<"connecting" | "running" | "closed" | "error">("connecting");
  const [error, setError] = useState("");
  const [shell, setShell] = useState("");
  const [exitReason, setExitReason] = useState("");
  const [exitCode, setExitCode] = useState<number | undefined>(undefined);
  const [exitSignal, setExitSignal] = useState<number | undefined>(undefined);
  const activeConn = useRef<Connection | null>(null);
  const activeSend = useRef<((action: Parameters<Connection["send"]>[0]) => void) | null>(null);
  const activeEnqueue = useRef<((task: () => Promise<void>) => void) | null>(null);
  const activeClearQueue = useRef<(() => void) | null>(null);
  const activeTerminal = useRef<Terminal | null>(null);
  const attach = useCallback(
    (terminal: Terminal, onInput: TerminalInputHandler, getDisplay: () => TerminalDisplayFacts) => {
      let live = true;
      let conn: Connection | undefined;
      let pending = 0;
      let typing = false;
      let applyingServerSize = false;
      type QueuedTask =
        | { kind: "paste"; run: () => Promise<void> }
        | { kind: "input"; chunks: Uint8Array[]; totalBytes: number };
      const inputQueue: QueuedTask[] = [];
      let drainingQueue = false;
      activeTerminal.current = terminal;
      const fail = (e: unknown) => {
        if (!live) return;
        live = false;
        inputQueue.length = 0;
        terminal.options.disableStdin = true;
        setError(e instanceof Error ? e.message : String(e));
        setState("error");
        conn?.end();
      };
      const send = (action: Parameters<Connection["send"]>[0]) => {
        if (!conn || observe || terminal.options.disableStdin) return;
        if (pending >= TERMINAL_MAX_PENDING_INPUTS) {
          fail(t("terminal.inputLimit"));
          return;
        }
        pending++;
        void conn
          .send(action)
          .catch(fail)
          .finally(() => pending--);
      };
      const sendDataBytes = (actionCase: "data" | "automatic", bytes: Uint8Array) => {
        for (let i = 0; i < bytes.length; i += TERMINAL_MAX_INPUT_BYTES) {
          send({
            case: actionCase,
            value: bytes.subarray(i, i + TERMINAL_MAX_INPUT_BYTES),
          });
        }
      };
      const sendAwait = async (action: Parameters<Connection["send"]>[0]) => {
        if (!live || !conn || observe || terminal.options.disableStdin) return;
        pending++;
        try {
          await conn.send(action);
        } catch (e) {
          fail(e);
        } finally {
          pending--;
        }
      };
      const drainQueue = () => {
        if (drainingQueue) return;
        drainingQueue = true;
        void (async () => {
          try {
            while (live && inputQueue.length > 0) {
              const task = inputQueue.shift();
              if (!task) break;
              if (task.kind === "paste") {
                await task.run();
              } else {
                const merged = new Uint8Array(task.totalBytes);
                let offset = 0;
                for (const chunk of task.chunks) {
                  merged.set(chunk, offset);
                  offset += chunk.length;
                }
                // Await each frame sequentially so draining queued input respects
                // backpressure and never trips TERMINAL_MAX_PENDING_INPUTS.
                for (let i = 0; live && i < merged.length; i += TERMINAL_MAX_INPUT_BYTES) {
                  await sendAwait({
                    case: "data",
                    value: merged.subarray(i, i + TERMINAL_MAX_INPUT_BYTES),
                  });
                }
              }
            }
          } finally {
            drainingQueue = false;
          }
        })();
      };
      const enqueue = (run: () => Promise<void>) => {
        if (!live || observe) return;
        if (inputQueue.length >= TERMINAL_MAX_PENDING_INPUTS) {
          toast.add({ title: t("terminal.tooManyFiles") });
          return;
        }
        inputQueue.push({ kind: "paste", run });
        drainQueue();
      };
      activeSend.current = send;
      activeEnqueue.current = enqueue;
      activeClearQueue.current = () => {
        inputQueue.length = 0;
      };
      const input = onInput((data, automatic) => {
        if (observe) return;
        if (canObserve && automatic && isFocusReport(data)) return;
        const bytes = new TextEncoder().encode(data);
        const actionCase = canObserve && automatic ? "automatic" : "data";
        // Keep human keystrokes behind any in-flight file paste upload so Enter
        // never submits before the pasted path arrives. Coalesce queued chunks
        // so normal typing during an upload never triggers the input limit.
        if (!automatic && (drainingQueue || inputQueue.length > 0)) {
          const maxQueuedBytes = TERMINAL_MAX_INPUT_BYTES * TERMINAL_MAX_PENDING_INPUTS;
          const tail = inputQueue[inputQueue.length - 1];
          if (tail?.kind === "input") {
            if (tail.totalBytes + bytes.length > maxQueuedBytes) {
              fail(t("terminal.inputLimit"));
              return;
            }
            tail.chunks.push(bytes);
            tail.totalBytes += bytes.length;
          } else {
            if (bytes.length > maxQueuedBytes) {
              fail(t("terminal.inputLimit"));
              return;
            }
            inputQueue.push({ kind: "input", chunks: [bytes], totalBytes: bytes.length });
          }
          drainQueue();
          return;
        }
        sendDataBytes(actionCase, bytes);
      });
      const resize = terminal.onResize(({ cols, rows }) => {
        if (applyingServerSize) return;
        send({ case: "size", value: { cols, rows, ...(typing ? { typing: true } : {}) } });
      });
      const textarea = canObserve && !observe ? terminal.textarea : undefined;
      const onFocus = () => {
        if (touchFirst) {
          typing = true;
          send({ case: "size", value: { cols: terminal.cols, rows: terminal.rows, typing: true } });
        }
        send({ case: "focus", value: true });
      };
      const onBlur = () => {
        if (typing) {
          typing = false;
          send({ case: "release", value: true });
        }
        send({ case: "focus", value: false });
      };
      textarea?.addEventListener("focus", onFocus);
      textarea?.addEventListener("blur", onBlur);
      setState("connecting");
      setExitReason("");
      setExitCode(undefined);
      setExitSignal(undefined);
      setLockedSize(null);
      void (async () => {
        try {
          const opened: TerminalConnectOptions = {
            cols: terminal.cols,
            rows: terminal.rows,
            observe,
            history: keepScrollback ? TERMINAL_DEFAULT_SCROLLBACK : 0,
            resumed,
            display: getDisplay(),
          };
          conn = await connect(opened);
          if (!live) return conn.end();
          activeConn.current = conn;
          let first = true;
          while (live) {
            const screen = await conn.next();
            if (!live) return;
            onScreen?.(screen);
            // Apply authoritative PTY grid in-band before consuming subsequent bytes.
            if (canObserve && screen.cols > 0 && screen.rows > 0) {
              const cols = Math.min(TERMINAL_MAX_DIMENSION, screen.cols);
              const rows = Math.min(TERMINAL_MAX_DIMENSION, screen.rows);
              if (terminal.cols !== cols || terminal.rows !== rows) {
                applyingServerSize = true;
                try {
                  terminal.resize(cols, rows);
                } finally {
                  applyingServerSize = false;
                }
              }
              setLockedSize(observe || !screen.leader ? { cols, rows } : null);
            }
            if (screen.restart) terminal.reset();
            if (screen.data.length)
              await new Promise<void>((resolve) => terminal.write(screen.data, resolve));
            if (!live) return;
            terminal.options.disableStdin = observe || !screen.running;
            setShell(screen.shell);
            if (!screen.running) {
              setExitReason(screen.reason);
              setExitCode(screen.exitCode);
              setExitSignal(screen.signal);
            }
            setState(screen.running ? "running" : "closed");
            if (native && !screen.running) {
              conn.end();
              return;
            }
            if (first && screen.running) {
              first = false;
              const passiveFollower =
                canObserve && (opened.resumed || (screen.cols > 0 && !screen.leader));
              if (!observe && !passiveFollower) {
                if (
                  !initialSize ||
                  terminal.cols !== opened.cols ||
                  terminal.rows !== opened.rows
                ) {
                  send({ case: "size", value: { cols: terminal.cols, rows: terminal.rows } });
                }
                if (!touchFirst) terminal.focus();
              }
            }
          }
        } catch (e) {
          fail(e);
        }
      })();
      return () => {
        live = false;
        inputQueue.length = 0;
        activeConn.current = null;
        activeSend.current = null;
        activeEnqueue.current = null;
        activeClearQueue.current = null;
        activeTerminal.current = null;
        textarea?.removeEventListener("focus", onFocus);
        textarea?.removeEventListener("blur", onBlur);
        conn?.end();
        resize.dispose();
        input.dispose();
      };
    },
    [
      connect,
      onScreen,
      native,
      keepScrollback,
      initialSize,
      canObserve,
      observe,
      resumed,
      touchFirst,
    ],
  );
  const handleDisplayChange = useCallback(
    (display: TerminalDisplayFacts) => {
      if (!canObserve || observe) return;
      const terminal = activeTerminal.current;
      // While mirroring another leader's grid, update display facts without
      // overwriting this viewer's preferred grid on the server.
      const sendGrid = lockedSize === null && terminal !== null;
      activeSend.current?.({
        case: "facts",
        value: {
          display,
          cols: sendGrid ? terminal.cols : 0,
          rows: sendGrid ? terminal.rows : 0,
        },
      });
    },
    [canObserve, observe, lockedSize],
  );
  const handlePasteFiles = useCallback(
    (files: File[]) => {
      if (observe || state !== "running") return;
      const conn = activeConn.current;
      if (!conn) return;
      if (files.length > TERMINAL_MAX_PUT_FILES) {
        toast.add({ title: t("terminal.tooManyFiles") });
        return;
      }
      const enqueue = activeEnqueue.current;
      if (!enqueue) return;
      enqueue(async () => {
        for (const file of files) {
          if (activeConn.current !== conn) return;
          const name = terminalPutName(file);
          if (file.size > TERMINAL_MAX_PUT_BYTES) {
            toast.add({ title: t("terminal.fileTooLarge", { name: privateText(name, hidden) }) });
            continue;
          }
          try {
            const blob = await conn.upload(file);
            if (activeConn.current !== conn) return;
            activeSend.current?.({ case: "put", value: { blob, name } });
          } catch (e) {
            if (activeConn.current !== conn) return;
            activeClearQueue.current?.();
            toast.add({
              title: privateText(e instanceof Error ? e.message : String(e), hidden),
            });
            return;
          }
        }
      });
    },
    [observe, state, hidden],
  );
  const exitStatus = terminalExitStatus(exitReason, exitCode, native, exitSignal);
  const closedLabel =
    exitStatus.key === "terminal.exitedCode"
      ? t(exitStatus.key, exitStatus.params)
      : exitStatus.key === "terminal.signaledNum"
        ? t(exitStatus.key, exitStatus.params)
        : t(exitStatus.key);
  const status =
    state === "error"
      ? privateText(error, hidden)
      : state === "running"
        ? t(observe ? "terminal.observing" : "command.running")
        : state === "connecting"
          ? t("terminal.connecting")
          : closedLabel;
  return (
    <div className="flex h-full min-h-0 flex-col bg-background">
      <div className="relative min-h-0 flex-1 overflow-hidden">
        {/* Preserve xterm and its dimensions while blocking both display and input. */}
        <div inert={hidden} className={hidden ? "invisible h-full" : "h-full"}>
          <TerminalSurface
            key={`${retry}:${observe ? 1 : 0}`}
            scrollback={native && !keepScrollback ? 0 : TERMINAL_DEFAULT_SCROLLBACK}
            maxCols={native && !keepScrollback ? TERMINAL_NATIVE_MAX_COLS : TERMINAL_MAX_DIMENSION}
            maxRows={native && !keepScrollback ? TERMINAL_NATIVE_MAX_ROWS : TERMINAL_MAX_DIMENSION}
            lockedSize={lockedSize}
            strictLock={observe}
            onUnlockSize={() => setLockedSize(null)}
            onReady={attach}
            onDisplayChange={handleDisplayChange}
            onPasteFiles={observe ? undefined : handlePasteFiles}
          />
        </div>
        {hidden && <div className="absolute inset-0 flex items-center justify-center">***</div>}
      </div>
      <ViewerStatusBar>
        <span className="flex min-w-0 items-center gap-2 ps-1" role="status">
          <span aria-hidden="true">
            <StatusMark
              label={status}
              busy={state === "connecting"}
              tone={state === "running" ? "success" : state === "error" ? "destructive" : "neutral"}
            />
          </span>
          {shell && <span className="font-mono text-foreground">{privateText(shell, hidden)}</span>}
          <ViewerStatusText className="px-0">{status}</ViewerStatusText>
        </span>

        <span className="ms-auto flex items-center gap-1">
          {canObserve && state === "running" && (
            <ViewerStatusButton
              onClick={() => {
                setResumed(false);
                setObserve((v) => !v);
              }}
            >
              <HugeiconsIcon icon={observe ? CommandLineIcon : EyeIcon} strokeWidth={2} />
              {t(observe ? "terminal.interact" : "terminal.observe")}
            </ViewerStatusButton>
          )}
          {canObserve && !observe && state === "running" && (
            <ViewerStatusButton onClick={() => activeSend.current?.({ case: "stop", value: true })}>
              <HugeiconsIcon icon={StopIcon} strokeWidth={2} />
              {t("terminal.stop")}
            </ViewerStatusButton>
          )}
          {(state === "error" || (native && state === "closed")) && (
            <ViewerStatusButton
              onClick={() => {
                setResumed(true);
                setRetry((n) => n + 1);
              }}
            >
              <HugeiconsIcon icon={PlayIcon} strokeWidth={2} />
              {t("terminal.reconnect")}
            </ViewerStatusButton>
          )}
        </span>
      </ViewerStatusBar>
    </div>
  );
}
