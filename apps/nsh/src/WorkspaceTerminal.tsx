import { newId } from "@vandra/app";
import { Button, Text } from "agentui/native";
import { cleanup, colorScheme, computed, effect, platform, Scroll, signal, View } from "nsh";
import { Terminal, type TerminalRef } from "nsh/base";
import type { NativeClient } from "./client/client.ts";
import type { Attached } from "./client/files.ts";
import {
  type TerminalChannel,
  type TerminalScreen,
  type TerminalSize,
  type TerminalState,
  TerminalStream,
} from "./client/terminal-stream.ts";
import { fileError, pickComposerFiles } from "./pick-composer-files.ts";
import { sharedText, t } from "./shared/messages.ts";
import {
  clampCellPixels,
  sameDisplayFacts,
  TERMINAL_DEFAULT_SCROLLBACK,
  TERMINAL_MAX_PUT_BYTES,
  TERMINAL_MAX_PUT_FILES,
  type TerminalDisplayFacts,
  terminalDisplayColors,
  terminalExitStatus,
} from "./shared/terminalProtocol.ts";
import { t as viewText } from "./views/messages.ts";

const AGENT_TAB = "__agent__";
const TERMINAL_FONT_SIZE = 13;
const TERMINAL_LINE_HEIGHT = 18;
const DEFAULT_CELL_WIDTH = 7.8;
const SERVER_RESIZE_SETTLE_MS = 140;

async function attachedToBlob(file: Attached): Promise<Blob> {
  if (file instanceof Blob) return file;
  const reader = file.open(0).getReader();
  const chunks: BlobPart[] = [];
  let total = 0;
  try {
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      if (!value) continue;
      total += value.byteLength;
      if (total > TERMINAL_MAX_PUT_BYTES) {
        await reader.cancel();
        throw new Error(t("terminal.fileTooLarge", { name: file.name }));
      }
      chunks.push(new Uint8Array(value));
    }
  } finally {
    reader.releaseLock();
  }
  return new Blob(chunks, { type: file.type });
}

function formatExitStatus(state: TerminalState, native: boolean): string {
  const status = terminalExitStatus(state.reason ?? "", state.exitCode, native, state.signal);
  if (status.key === "terminal.exitedCode" || status.key === "terminal.signaledNum") {
    return t(status.key, status.params);
  }
  return sharedText(status.key);
}

export function WorkspaceTerminal(props: {
  client: NativeClient;
  inputEnabled?: () => boolean;
  session: string;
  connected: boolean;
  liveAgentTerminal?: boolean;
}) {
  const context = computed(() =>
    JSON.stringify([props.session, props.connected, Boolean(props.liveAgentTerminal)]),
  );
  const shells = signal<NonNullable<TerminalScreen["terminals"]>["items"]>([]);
  const selected = signal(props.liveAgentTerminal ? AGENT_TAB : "");
  const observe = signal(false);
  const resumed = signal(false);
  const retry = signal(0);
  const listRetry = signal(0);
  const error = signal("");
  const notice = signal("");
  const state = signal<TerminalState>({ phase: "closed", shell: "" });
  const lockedSize = signal<TerminalSize | null>(null);
  const viewport = signal<{ width: number; height: number }>({ width: 0, height: 0 });
  const sizeReady = signal(false);
  const ref = signal<TerminalRef | undefined>(undefined);
  const touchFirst = platform.idiom === "phone";

  let stream: TerminalStream | undefined;
  let size: TerminalSize = { cols: 80, rows: 24 };
  let cellWidth = DEFAULT_CELL_WIDTH;
  let creating = "";
  let lastDisplay: TerminalDisplayFacts | null = null;
  let lastViewport = { width: 0, height: 0 };
  let resizeWaiter:
    | {
        target: TerminalSize;
        resolve: () => void;
        timer: ReturnType<typeof setTimeout>;
      }
    | undefined;

  const isAgentTab = () => selected() === AGENT_TAB && Boolean(props.liveAgentTerminal);

  const settleResizeWaiter = (got?: TerminalSize) => {
    const waiter = resizeWaiter;
    if (!waiter) return;
    if (got && (got.cols !== waiter.target.cols || got.rows !== waiter.target.rows)) return;
    clearTimeout(waiter.timer);
    resizeWaiter = undefined;
    waiter.resolve();
  };

  const waitForGrid = (target: TerminalSize): Promise<void> => {
    if (size.cols === target.cols && size.rows === target.rows) return Promise.resolve();
    settleResizeWaiter();
    return new Promise<void>((resolve) => {
      const timer = setTimeout(() => {
        if (resizeWaiter?.resolve === resolve) resizeWaiter = undefined;
        resolve();
      }, SERVER_RESIZE_SETTLE_MS);
      resizeWaiter = { target, resolve, timer };
    });
  };

  const currentDisplay = (): TerminalDisplayFacts => {
    const scheme = colorScheme() === "dark" ? "dark" : "light";
    const colors = terminalDisplayColors(scheme);
    const pixels = clampCellPixels(cellWidth, TERMINAL_LINE_HEIGHT);
    return {
      fg: colors.fg,
      bg: colors.bg,
      cursor: colors.cursor,
      cellWidth: pixels.cellWidth,
      cellHeight: pixels.cellHeight,
    };
  };

  // Fallback so a zero-layout test environment still connects cleanly.
  effect(() => {
    if (sizeReady()) return;
    const timer = setTimeout(() => sizeReady.set(true), 80);
    cleanup(() => clearTimeout(timer));
  });

  // Watch workspace shell list and keep default tab synced with session / liveTerminal.
  let lastSession = "";
  effect(() => {
    const [session, connected, liveAgent] = JSON.parse(context()) as [string, boolean, boolean];
    listRetry();
    const sessionChanged = session !== lastSession;
    lastSession = session;
    shells.set([]);
    error.set("");
    notice.set("");
    if (sessionChanged) {
      observe.set(false);
      resumed.set(false);
      lockedSize.set(null);
      selected.set(liveAgent ? AGENT_TAB : "");
    } else if (liveAgent && !selected()) {
      selected.set(AGENT_TAB);
    } else if (!liveAgent && selected() === AGENT_TAB) {
      selected.set("");
    }
    if (!connected || !session) return;
    let live = true;
    let channel: TerminalChannel | undefined;
    cleanup(() => {
      live = false;
      channel?.end();
    });
    void (async () => {
      try {
        channel = await props.client.workspaceTerminal(session, "", false);
        if (!live) return channel.end();
        while (live) {
          const screen = await channel.next();
          if (!live) return;
          if (screen.terminals) {
            shells.set(screen.terminals.items.slice(0, 16));
          }
        }
      } catch (cause) {
        if (live) error.set(String(cause));
      } finally {
        channel?.end();
      }
    })();
  });

  // Attach to either the live plugin terminal (native: true) or a workspace shell.
  effect(() => {
    const terminal = selected();
    const [session, connected, liveAgent] = JSON.parse(context()) as [string, boolean, boolean];
    const sink = ref();
    const obs = observe();
    const isResumed = resumed();
    retry();
    const ready = sizeReady();
    if (!sink || !terminal || !connected || !session) {
      state.set({ phase: "closed", shell: "" });
      lockedSize.set(null);
      return;
    }
    const agentMode = terminal === AGENT_TAB && liveAgent;
    if (agentMode && !ready) return;

    sink.reset();
    notice.set("");
    lockedSize.set(null);
    lastDisplay = null;

    if (agentMode) {
      const openedSize = { ...size };
      const initialDisplay = currentDisplay();
      lastDisplay = initialDisplay;
      const current = new TerminalStream(
        sink,
        (next) => {
          state.set(next);
          if (next.lockedSize !== undefined) lockedSize.set(next.lockedSize);
        },
        undefined,
        {
          native: true,
          canObserve: true,
          observe: obs,
          initialSize: true,
          resumed: isResumed,
          touchFirst,
          openedSize,
          onServerSize: async (target, leader) => {
            const nextLocked = obs || !leader ? target : null;
            const prevLocked = lockedSize();
            lockedSize.set(nextLocked);
            if (nextLocked) {
              await waitForGrid(target);
            } else if (prevLocked) {
              const vp = viewport();
              if (vp.width > 0 && vp.height > 0) {
                const localTarget = {
                  cols: Math.max(1, Math.floor(vp.width / cellWidth)),
                  rows: Math.max(1, Math.floor(vp.height / TERMINAL_LINE_HEIGHT)),
                };
                await waitForGrid(localTarget);
              }
            }
          },
        },
      );
      stream = current;
      current.resize(openedSize.cols, openedSize.rows);
      void current.connect(() =>
        props.client.agentTerminal(session, {
          cols: openedSize.cols,
          rows: openedSize.rows,
          observe: obs,
          history: TERMINAL_DEFAULT_SCROLLBACK,
          resumed: isResumed,
          display: initialDisplay,
        }),
      );
      cleanup(() => {
        settleResizeWaiter();
        current.focus(false);
        current.close();
        if (stream === current) stream = undefined;
      });
      return;
    }

    const current = new TerminalStream(sink, state.set);
    stream = current;
    current.resize(size.cols, size.rows);
    const start = creating === terminal;
    creating = "";
    void current.connect(() => props.client.workspaceTerminal(session, terminal, start));
    cleanup(() => {
      current.close();
      if (stream === current) stream = undefined;
    });
  });

  // Push updated light/dark display facts to live plugin terminals.
  effect(() => {
    const scheme = colorScheme();
    const currentState = state();
    if (!isAgentTab() || observe() || currentState.phase !== "running" || !stream) return;
    void scheme;
    const next = currentDisplay();
    if (sameDisplayFacts(lastDisplay, next)) return;
    lastDisplay = next;
    stream.facts(next);
  });

  // Sync panel focus / release state with live plugin terminals.
  effect(() => {
    const enabled = props.inputEnabled?.() !== false;
    const currentState = state();
    if (!isAgentTab() || observe() || currentState.phase !== "running" || !stream) return;
    stream.focus(enabled);
  });

  const handlePutFile = async () => {
    if (!stream || !isAgentTab() || observe() || state().phase !== "running") return;
    notice.set("");
    try {
      const picked = await pickComposerFiles(false, {
        files: TERMINAL_MAX_PUT_FILES,
        each: TERMINAL_MAX_PUT_BYTES,
      });
      if (picked.error) notice.set(picked.error);
      if (!picked.files.length) return;
      const blobs: { file: Blob; name: string; type: string }[] = [];
      for (const file of picked.files) {
        blobs.push({ file: await attachedToBlob(file), name: file.name, type: file.type });
      }
      stream.putFiles(blobs, (item) => {
        if (item.key === "tooMany") notice.set(sharedText("terminal.tooManyFiles"));
        else if (item.key === "tooLarge")
          notice.set(t("terminal.fileTooLarge", { name: item.name }));
        else notice.set(item.message);
      });
    } catch (cause) {
      notice.set(fileError(cause));
    }
  };

  const terminalStyle = () => {
    const locked = lockedSize();
    const vp = viewport();
    const cursor =
      state().phase === "running" && !observe() ? ("text" as const) : ("auto" as const);
    if (locked) {
      const width = Math.max(1, Math.ceil(locked.cols * cellWidth) + 1);
      const height = Math.max(1, locked.rows * TERMINAL_LINE_HEIGHT);
      return { width, height, cursor };
    }
    if (vp.width > 0 && vp.height > 0) {
      return { width: vp.width, height: vp.height, cursor };
    }
    return { cursor };
  };

  const statusText = () => {
    if (!props.connected) return sharedText("terminal.disconnected");
    const current = state();
    if (current.error) return current.error;
    if (notice()) return notice();
    if (current.phase === "running") {
      return sharedText(isAgentTab() && observe() ? "terminal.observing" : "command.running");
    }
    if (current.phase === "connecting") return sharedText("terminal.connecting");
    return formatExitStatus(current, isAgentTab());
  };

  return (
    <View class="flex-1 min-h-0 bg-background">
      <Scroll
        horizontal
        keyboardShouldPersistTaps="handled"
        class="shrink-0 border-b border-border"
      >
        <View class="flex-row items-center gap-1 p-1">
          <If when={Boolean(props.liveAgentTerminal)}>
            <Button
              testID="agent-terminal-tab"
              size="sm"
              variant={selected() === AGENT_TAB ? "secondary" : "ghost"}
              onPress={() => {
                resumed.set(false);
                selected.set(AGENT_TAB);
              }}
            >
              {sharedText("terminal.agent")}
            </Button>
          </If>
          <Each of={shells()}>
            {(shell) => (
              <Button
                size="sm"
                variant={selected() === shell().id ? "secondary" : "ghost"}
                onPress={() => selected.set(shell().id)}
              >
                {t("terminal.number", { number: shell().number })}
              </Button>
            )}
          </Each>
          <Button
            size="sm"
            variant="ghost"
            disabled={!props.connected || shells().length >= 16 || state().phase === "connecting"}
            onPress={() => {
              creating = newId();
              selected.set(creating);
            }}
          >
            {sharedText("terminal.new")}
          </Button>
        </View>
      </Scroll>
      <If when={error()}>
        <View class="flex-row items-center gap-2 p-2">
          <Text class="min-w-0 flex-1">{error()}</Text>
          <Button size="sm" class="shrink-0" onPress={() => listRetry.set(listRetry() + 1)}>
            {sharedText("terminal.reconnect")}
          </Button>
        </View>
      </If>
      <View
        class="flex-1 min-h-0"
        onLayout={({ bounds: { size: box } }) => {
          const width = Math.floor(box.width);
          const height = Math.floor(box.height);
          if (width <= 0 || height <= 0) return;
          const changed = width !== lastViewport.width || height !== lastViewport.height;
          if (!changed) return;
          const hadViewport = lastViewport.width > 0 && lastViewport.height > 0;
          lastViewport = { width, height };
          viewport.set({ width, height });
          // Resizing the container while interactive unlocks a mirrored remote
          // leader grid so this viewer claims the new dimensions.
          if (hadViewport && lockedSize() && !observe() && isAgentTab()) {
            lockedSize.set(null);
            const cols = Math.max(1, Math.floor(width / cellWidth));
            const rows = Math.max(1, Math.floor(height / TERMINAL_LINE_HEIGHT));
            stream?.resize(cols, rows, { userInitiated: true });
          }
        }}
      >
        <Scroll horizontal keyboardShouldPersistTaps="handled" class="flex-1 min-h-0">
          <Terminal
            testID="workspace-terminal"
            ref={ref.set}
            class="flex-1 min-h-0 bg-background text-foreground font-mono"
            style={terminalStyle()}
            fontSize={TERMINAL_FONT_SIZE}
            lineHeight={TERMINAL_LINE_HEIGHT}
            cursorClass={isAgentTab() && observe() ? "opacity-0" : "bg-foreground w-0.5"}
            scrollback={TERMINAL_DEFAULT_SCROLLBACK}
            onData={({ data }) => {
              if (props.inputEnabled?.() !== false) stream?.input(data);
            }}
            onResize={(next) => {
              size = next;
              const locked = lockedSize();
              const vp = viewport();
              if (!locked && vp.width > 0 && next.cols > 0) {
                cellWidth = vp.width / (next.cols + 0.5);
              }
              if (!sizeReady()) sizeReady.set(true);
              settleResizeWaiter(next);
              stream?.resize(next.cols, next.rows);
            }}
          />
        </Scroll>
      </View>
      <View class="flex-row items-center gap-2 px-3 py-1 shrink-0">
        <Text size="xs" tone="muted" class="min-w-0 shrink truncate">
          {state().shell}
        </Text>
        <Text size="xs" tone="muted" class="flex-1 min-w-0 truncate">
          {statusText()}
        </Text>
        <If when={isAgentTab() && state().phase === "running" && props.connected}>
          <Button
            testID="terminal-observe-toggle"
            size="sm"
            variant="ghost"
            onPress={() => {
              resumed.set(false);
              observe.set(!observe());
            }}
          >
            {sharedText(observe() ? "terminal.interact" : "terminal.observe")}
          </Button>
        </If>
        <If when={isAgentTab() && !observe() && state().phase === "running" && props.connected}>
          <Button
            testID="terminal-put-file"
            size="sm"
            variant="ghost"
            onPress={() => void handlePutFile()}
          >
            {viewText("terminal.attach")}
          </Button>
        </If>
        <If
          when={
            (state().phase === "error" || (isAgentTab() && state().phase === "closed")) &&
            props.connected
          }
        >
          <Button
            size="sm"
            variant="ghost"
            onPress={() => {
              if (isAgentTab()) resumed.set(true);
              retry.set(retry() + 1);
            }}
          >
            {sharedText("terminal.reconnect")}
          </Button>
        </If>
        <If when={state().phase === "running" && props.connected && !(isAgentTab() && observe())}>
          <Button size="sm" variant="ghost" onPress={() => stream?.stop()}>
            {sharedText("terminal.stop")}
          </Button>
        </If>
      </View>
    </View>
  );
}
