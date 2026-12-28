import { CommandLineIcon, EyeIcon, PlayIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { openWorkspaceTerminal } from "@vandra/app";
import type { Terminal } from "@xterm/xterm";
import { useCallback, useState } from "react";
import { StatusMark } from "@/components/status-mark";
import { ViewerStatusBar, ViewerStatusButton, ViewerStatusText } from "@/components/viewer";
import { useTouchFirst } from "@/hooks/use-touch-first";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { TerminalSurface } from "../shared/TerminalSurface.tsx";

type Connection = Awaited<ReturnType<typeof openWorkspaceTerminal>>;

type TerminalConnectOptions = { cols: number; rows: number; observe: boolean };

const defaultScrollback = 1500;
const maxTerminalDimension = 1000;
const nativeMaxCols = 320;
const nativeMaxRows = 120;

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
  const [observe, setObserve] = useState(false);
  const touchFirst = useTouchFirst();
  const hidden = useMasking();
  const [state, setState] = useState<"connecting" | "running" | "closed" | "error">("connecting");
  const [error, setError] = useState("");
  const [shell, setShell] = useState("");
  const attach = useCallback(
    (terminal: Terminal, onInput: Terminal["onData"]) => {
      let live = true;
      let conn: Connection | undefined;
      let pending = 0;
      let typing = false;
      const fail = (e: unknown) => {
        if (!live) return;
        live = false;
        terminal.options.disableStdin = true;
        setError(e instanceof Error ? e.message : String(e));
        setState("error");
        conn?.end();
      };
      const send = (action: Parameters<Connection["send"]>[0]) => {
        if (!conn || observe || terminal.options.disableStdin) return;
        if (pending >= 32) {
          fail(t("terminal.inputLimit"));
          return;
        }
        pending++;
        void conn
          .send(action)
          .catch(fail)
          .finally(() => pending--);
      };
      const input = onInput((data) => {
        if (observe) return;
        const bytes = new TextEncoder().encode(data);
        for (let i = 0; i < bytes.length; i += 16384)
          send({ case: "data", value: bytes.subarray(i, i + 16384) });
      });
      const resize = terminal.onResize(({ cols, rows }) =>
        send({ case: "size", value: { cols, rows, ...(typing ? { typing: true } : {}) } }),
      );
      const textarea = canObserve && !observe && touchFirst ? terminal.textarea : undefined;
      const onFocus = () => {
        typing = true;
        send({ case: "size", value: { cols: terminal.cols, rows: terminal.rows, typing: true } });
      };
      const onBlur = () => {
        if (!typing) return;
        typing = false;
        send({ case: "release", value: true });
      };
      textarea?.addEventListener("focus", onFocus);
      textarea?.addEventListener("blur", onBlur);
      setState("connecting");
      void (async () => {
        try {
          const opened = { cols: terminal.cols, rows: terminal.rows, observe };
          conn = await connect(opened);
          if (!live) return conn.end();
          let first = true;
          while (live) {
            const screen = await conn.next();
            if (!live) return;
            onScreen?.(screen);
            if (screen.restart) terminal.reset();
            if (screen.data.length)
              await new Promise<void>((resolve) => terminal.write(screen.data, resolve));
            if (!live) return;
            terminal.options.disableStdin = observe || !screen.running;
            setShell(screen.shell);
            setState(screen.running ? "running" : "closed");
            if (native && !screen.running) {
              conn.end();
              return;
            }
            if (first && screen.running) {
              first = false;
              if (!observe) {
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
        textarea?.removeEventListener("focus", onFocus);
        textarea?.removeEventListener("blur", onBlur);
        conn?.end();
        resize.dispose();
        input.dispose();
      };
    },
    [connect, onScreen, native, initialSize, canObserve, observe, touchFirst],
  );
  const status =
    state === "error"
      ? privateText(error, hidden)
      : state === "running"
        ? t(observe ? "terminal.observing" : "command.running")
        : state === "connecting"
          ? t("terminal.connecting")
          : t(native ? "command.exited" : "terminal.closed");
  return (
    <div className="flex h-full min-h-0 flex-col bg-background">
      <div className="relative min-h-0 flex-1 overflow-hidden">
        {/* Preserve xterm and its dimensions while blocking both display and input. */}
        <div inert={hidden} className={hidden ? "invisible h-full" : "h-full"}>
          <TerminalSurface
            key={`${retry}:${observe ? 1 : 0}`}
            scrollback={native && !keepScrollback ? 0 : defaultScrollback}
            maxCols={native && !keepScrollback ? nativeMaxCols : maxTerminalDimension}
            maxRows={native && !keepScrollback ? nativeMaxRows : maxTerminalDimension}
            onReady={attach}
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
            <ViewerStatusButton onClick={() => setObserve((v) => !v)}>
              <HugeiconsIcon icon={observe ? CommandLineIcon : EyeIcon} strokeWidth={2} />
              {t(observe ? "terminal.interact" : "terminal.observe")}
            </ViewerStatusButton>
          )}
          {(state === "error" || (native && state === "closed")) && (
            <ViewerStatusButton onClick={() => setRetry((n) => n + 1)}>
              <HugeiconsIcon icon={PlayIcon} strokeWidth={2} />
              {t("terminal.reconnect")}
            </ViewerStatusButton>
          )}
        </span>
      </ViewerStatusBar>
    </div>
  );
}
