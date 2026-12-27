import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import { Uncertain } from "@openvandra/keywire/state";
import {
  AgentMessageSchema,
  AgentSchema,
  ItemSchema,
  ProjectSchema,
  SessionSchema,
  SessionState,
  TurnSchema,
  UserMessageSchema,
} from "@vandra/app";
import { AgentApp, AgentAppHeader, AgentAppSidebar, Button } from "agentui/native";
import { mount, Storage, signal, View } from "nsh";
import { Conversation } from "./src/Conversation.tsx";
import { NativeClient } from "./src/client/client.ts";
import { Drafts } from "./src/client/drafts.ts";
import { languagePreference } from "./src/language.ts";

const agent = create(AgentSchema, {
  id: "fake",
  name: "Synthetic agent",
  compact: true,
  models: [{ id: "m1", name: "Synthetic model" }],
  permissions: [{ id: "ask", label: "Ask first" }],
});

const epoch = new Uint8Array([1]);

mount(() => {
  const ready = signal(false);
  const drafts = new Drafts({ read: async () => null, write: async () => {} });
  const client = new NativeClient(undefined, drafts);

  type HeldSend = {
    session: string;
    text: string;
    node?: string;
    sentId?: string;
    files: number[];
    resolve: () => void;
    reject: (err: Error) => void;
  };
  const held: HeldSend[] = [];
  const log: { session: string; text: string; node?: string; files: number[] }[] = [];
  const record = () => {
    void Storage.setItem("send-log", JSON.stringify(log));
    void Storage.setItem("held-count", String(held.length));
  };

  let nextItemId = 1;
  const itemsBySession: Record<string, ReturnType<typeof create<typeof ItemSchema>>[]> = {
    s1: [
      create(ItemSchema, {
        id: "seed-1",
        kind: { case: "agent", value: create(AgentMessageSchema, { text: "Ready on S1" }) },
      }),
    ],
    s2: [
      create(ItemSchema, {
        id: "seed-2",
        kind: { case: "agent", value: create(AgentMessageSchema, { text: "Ready on S2" }) },
      }),
    ],
  };

  const s1 = create(SessionSchema, {
    id: "s1",
    title: "Session One",
    agent: "fake",
    model: "m1",
    cwd: "/laptop/app",
    state: SessionState.IDLE,
  });
  const s2 = create(SessionSchema, {
    id: "s2",
    title: "Session Two",
    agent: "fake",
    model: "m1",
    cwd: "/laptop/app",
    state: SessionState.IDLE,
  });

  Object.assign(client.snapshot, {
    phase: "paired",
    connected: true,
    networkId: "net1",
    networkName: "Synthetic",
    nodeId: "nodeA",
    nodeName: "Node A",
    nodeOS: "macos",
    sessionsReady: true,
    turnsReady: true,
    agents: [agent],
    projects: [create(ProjectSchema, { path: "/laptop/app" })],
    sessions: [s1, s2],
    selected: "s1",
    items: itemsBySession.s1,
    transcriptBase: 0n,
    moreHistory: false,
    loadingHistory: false,
    historyLimited: false,
    itemOffsets: new Map(itemsBySession.s1.map((item, i) => [item.id, BigInt(i)])),
    turnRecords: [create(TurnSchema, { id: "turn-0", start: 0n, epoch })],
    transcriptEpoch: epoch,
    unsent: [],
  });
  const state = signal({ ...client.snapshot });

  const syncSession = (id: string) => {
    const items = itemsBySession[id] ?? [];
    client.snapshot.selected = id;
    client.snapshot.items = [...items];
    client.snapshot.itemOffsets = new Map(items.map((item, i) => [item.id, BigInt(i)]));
    state.set({ ...client.snapshot });
  };

  let mode = "hold";
  client.findFiles = async () => ({ files: [] }) as never;
  client.sendTo = async (
    session,
    text,
    files = [],
    _steer = false,
    originNode?,
    _upload?,
    sentId?,
  ) => {
    const fileSizes = files.map((f) => f.size);
    log.push({ session, text, node: originNode, files: fileSizes });
    record();
    if (mode === "uncertain") {
      throw new Uncertain(new Uint8Array(16), "synthetic uncertain outcome");
    }
    if (mode === "hold") {
      await new Promise<void>((resolve, reject) => {
        held.push({ session, text, node: originNode, sentId, files: fileSizes, resolve, reject });
        record();
      });
    }
  };

  void (async () => {
    mode = (await Storage.getItem("sendMode")) ?? "hold";
    languagePreference.set("en");
    if ((await Storage.getItem("running")) === "yes") {
      s1.state = SessionState.RUNNING;
      state.set({ ...client.snapshot });
    }
    record();
    ready.set(true);
    await Storage.setItem("ready", "yes");
  })();

  const settleNext = (ok: boolean) => {
    const item = held.shift();
    record();
    if (!item) return;
    if (!ok) {
      item.reject(new Error("Synthetic send failure"));
      return;
    }
    // Simulate Node pushing back the committed user message and settling outbox.
    const list = itemsBySession[item.session] ?? [];
    list.push(
      create(ItemSchema, {
        id: `committed-${nextItemId++}`,
        kind: { case: "user", value: create(UserMessageSchema, { text: item.text }) },
      }),
    );
    itemsBySession[item.session] = list;
    if (client.snapshot.selected === item.session) {
      syncSession(item.session);
    }
    item.resolve();
  };

  return (
    <View class="flex-1 min-h-0 bg-background">
      <If when={ready()}>
        <AgentApp
          sidebar={() => (
            <AgentAppSidebar
              current={{ conversation: state().selected }}
              conversations={[
                { id: "s1", title: "Session One" },
                { id: "s2", title: "Session Two" },
              ]}
              onSelect={({ target }) => {
                if (target.conversation) syncSession(target.conversation);
              }}
            />
          )}
        >
          <AgentAppHeader
            title="Local First Probe"
            actions={() => (
              <View class="flex-row gap-1">
                <Button testID="ctrl-ok" size="sm" variant="ghost" onPress={() => settleNext(true)}>
                  Ok
                </Button>
                <Button
                  testID="ctrl-fail"
                  size="sm"
                  variant="ghost"
                  onPress={() => settleNext(false)}
                >
                  Fail
                </Button>
                <Button
                  testID="ctrl-s1"
                  size="sm"
                  variant="ghost"
                  onPress={() => syncSession("s1")}
                >
                  S1
                </Button>
                <Button
                  testID="ctrl-s2"
                  size="sm"
                  variant="ghost"
                  onPress={() => syncSession("s2")}
                >
                  S2
                </Button>
              </View>
            )}
          />
          <Conversation client={client} snapshot={state()} />
        </AgentApp>
      </If>
    </View>
  );
});
