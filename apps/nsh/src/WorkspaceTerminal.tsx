import { newId } from "@vandra/app";
import { Button, Text } from "agentui/native";
import { cleanup, computed, effect, Scroll, signal, View } from "nsh";
import { Terminal, type TerminalRef } from "nsh/base";
import type { NativeClient } from "./client/client.ts";
import {
  type TerminalChannel,
  type TerminalScreen,
  type TerminalState,
  TerminalStream,
} from "./client/terminal-stream.ts";
import { sharedText } from "./views/messages.ts";

export function WorkspaceTerminal(props: {
  client: NativeClient;
  inputEnabled?: () => boolean;
  session: string;
  connected: boolean;
}) {
  const context = computed(() => JSON.stringify([props.session, props.connected]));
  const shells = signal<NonNullable<TerminalScreen["terminals"]>["items"]>([]);
  const selected = signal("");
  const retry = signal(0);
  const listRetry = signal(0);
  const error = signal("");
  const state = signal<TerminalState>({ phase: "closed", shell: "" });
  const ref = signal<TerminalRef | undefined>(undefined);
  let stream: TerminalStream | undefined;
  let size = { cols: 80, rows: 24 };
  let creating = "";
  effect(() => {
    const [session, connected] = JSON.parse(context()) as [string, boolean];
    listRetry();
    shells.set([]);
    selected.set("");
    error.set("");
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
  effect(() => {
    const terminal = selected();
    const [session, connected] = JSON.parse(context()) as [string, boolean];
    const sink = ref();
    retry();
    if (!sink || !terminal || !connected) return;
    sink.reset();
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
  return (
    <View class="flex-1 min-h-0 bg-background">
      <Scroll
        horizontal
        keyboardShouldPersistTaps="handled"
        class="shrink-0 border-b border-border"
      >
        <View class="flex-row items-center gap-1 p-1">
          <Each of={shells()}>
            {(shell) => (
              <Button
                size="sm"
                variant={selected() === shell().id ? "secondary" : "ghost"}
                onPress={() => selected.set(shell().id)}
              >{`Terminal ${shell().number}`}</Button>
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
            New terminal
          </Button>
        </View>
      </Scroll>
      <If when={error()}>
        <View class="flex-row items-center gap-2 p-2">
          <Text>{error()}</Text>
          <Button size="sm" onPress={() => listRetry.set(listRetry() + 1)}>
            Reconnect
          </Button>
        </View>
      </If>
      <Terminal
        testID="workspace-terminal"
        ref={ref.set}
        class="flex-1 min-h-0 bg-background text-foreground font-mono"
        style={{ cursor: state().phase === "running" ? "text" : "auto" }}
        cursorClass="bg-foreground w-0.5"
        scrollback={1500}
        onData={({ data }) => {
          if (props.inputEnabled?.() !== false) stream?.input(data);
        }}
        onResize={(next) => {
          size = next;
          stream?.resize(next.cols, next.rows);
        }}
      />
      <View class="flex-row items-center gap-2 px-3 py-1 shrink-0">
        <Text size="xs" tone="muted">
          {state().shell}
        </Text>
        <Text size="xs" tone="muted">
          {!props.connected
            ? "Disconnected"
            : state().error ||
              sharedText(
                state().phase === "running"
                  ? "command.running"
                  : state().phase === "connecting"
                    ? "terminal.connecting"
                    : "terminal.closed",
              )}
        </Text>
        <If when={state().phase === "error" && props.connected}>
          <Button size="sm" variant="ghost" onPress={() => retry.set(retry() + 1)}>
            Reconnect
          </Button>
        </If>
        <If when={state().phase === "running" && props.connected}>
          <Button size="sm" variant="ghost" onPress={() => stream?.stop()}>
            Stop
          </Button>
        </If>
      </View>
    </View>
  );
}
