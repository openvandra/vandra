import "./src/runtime/message-channel.ts";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { type Remote, Uncertain } from "@openvandra/keywire/state";
import {
  AgentSchema,
  AgentState,
  DeviceSchema,
  ItemSchema,
  liveLog,
  OptionKind,
  ProviderKind,
  ProviderSchema,
  QueuedMessageSchema,
  QueueIndexSchema,
  queueCollection,
  RequestSchema,
  SendMessageSchema,
  SentMessage_State,
  SessionState,
  TurnSchema,
  transcriptLog,
  turnsCollection,
} from "@vandra/app";
import { Button, Text } from "agentui/native";
import { cleanup, keymap, mount, Storage, signal, View } from "nsh";
import { receipt } from "./src/a2ui/receipt.ts";
import { sendCardReply } from "./src/a2ui/send.ts";
import { Conversation } from "./src/Conversation.tsx";
import type { NativeClient, Snapshot } from "./src/client/client.ts";
import { machine, paired } from "./src/client/resume-machines.ts";
import { toldMirror, toldOn } from "./src/client/told-mirror.ts";
import { languagePreference } from "./src/language.ts";
import { localSendsFor, UnverifiedReply } from "./src/local-sends.ts";
import { SettingsPage } from "./src/views/SettingsPage.tsx";

const session = "release";
const key = "publish:region";
const user = (id: string, value: string) =>
  create(ItemSchema, { id, kind: { case: "user", value: { text: value } } });
const content = (
  editable: boolean,
  shared = false,
  surfaceId = "region",
  label = "West",
  update = false,
) => [
  user("ask", "Choose the release region."),
  create(ItemSchema, {
    id: "first",
    kind: { case: "agent", value: { text: "Check the release settings." } },
  }),
  create(ItemSchema, {
    id: update ? "update" : surfaceId === "region" ? "publish" : surfaceId,
    kind: {
      case: "toolCall",
      value: {
        nodeTool: "ui_show",
        tool: "ui_show",
        title: "ui_show",
        callId: update ? "update" : surfaceId,
      },
    },
  }),
  create(ItemSchema, {
    id: update ? "updated" : `${surfaceId}-result`,
    kind: {
      case: "toolResult",
      value: {
        callId: update ? "update" : surfaceId,
        output: JSON.stringify({
          a2ui: {
            surfaceId,
            messages: [
              {
                version: "1.0",
                [update ? "updateComponents" : "createSurface"]: {
                  surfaceId,
                  components: [
                    ...(editable
                      ? [
                          {
                            id: "root",
                            component: "Column",
                            children: shared ? ["note", "copy", "submit"] : ["note", "submit"],
                          },
                          {
                            id: "note",
                            component: "TextField",
                            label: "Note",
                            value: { "@path": "/form/note" },
                          },
                          ...(shared
                            ? [
                                {
                                  id: "copy",
                                  component: "TextField",
                                  label: "Final note",
                                  value: { "@path": "/form/note" },
                                },
                              ]
                            : []),
                        ]
                      : []),
                    {
                      component: "Button",
                      id: editable ? "submit" : "root",
                      child: "label",
                      action: {
                        event: {
                          name: "pick",
                          context: editable ? { note: { "@path": "/form/note" } } : {},
                        },
                      },
                    },
                    { component: "Text", id: "label", text: label },
                  ],
                  dataModel: { form: { note: "" } },
                },
              },
            ],
          },
        }),
      },
    },
  }),
];

const rebind = (change = "path", id = "rebind") => [
  create(ItemSchema, {
    id,
    kind: { case: "toolCall", value: { nodeTool: "ui_show", tool: "ui_show", callId: id } },
  }),
  create(ItemSchema, {
    id: `${id}-result`,
    kind: {
      case: "toolResult",
      value: {
        callId: id,
        output: JSON.stringify({
          a2ui: {
            surfaceId: "region",
            messages: [
              {
                version: "1.0",
                ...(change === "delete"
                  ? { deleteSurface: { surfaceId: "region" } }
                  : {
                      updateComponents: {
                        surfaceId: "region",
                        components: [
                          change === "solo"
                            ? { id: "root", component: "Column", children: ["copy", "submit"] }
                            : change === "hidden"
                              ? { id: "root", component: "Column", children: ["note", "submit"] }
                              : {
                                  id: "copy",
                                  component: change === "replaced" ? "Text" : "TextField",
                                  label: "Other field",
                                  text: "Other field",
                                  value:
                                    change === "unbound"
                                      ? ""
                                      : {
                                          "@path": change === "path" ? "/form/other" : "/form/note",
                                          ...(change === "call" ? { "@call": "example" } : {}),
                                        },
                                },
                        ],
                      },
                    }),
              },
            ],
          },
        }),
      },
    },
  }),
];

// Only the transport, synchronized messages and the failed storage write
// are fixtures. Conversation builds the local pending rows and the card.
mount(() => {
  const state = signal<Snapshot>();
  const settings = signal(false);
  let client!: NativeClient;
  let finish: (() => void) | undefined;
  let stop: (() => void) | undefined;
  cleanup(() => stop?.());
  let items = content(false);
  let history = items;
  let remote = "";
  let projected = false;
  let signedOut = false;
  let durable = "";
  let reset = false;
  let switchWithQueue = false;
  let log: Parameters<Remote["log"]>[1] | undefined;
  const epoch = new Uint8Array([7]);
  const encode = () => items.map((item) => toBinary(ItemSchema, item));
  const actions: Record<string, () => void> = {};
  const sync = () => {
    if (log) {
      state.set(client.snapshot);
      return;
    }
    const queued = remote
      ? create(QueueIndexSchema, { starting: { text: "Selected: East", sentId: receipt(remote) } })
          .starting
      : undefined;
    const queueEntries =
      switchWithQueue && client.snapshot.selected === session
        ? [create(QueuedMessageSchema, { id: 7n, text: "Check release notes" })]
        : [];
    client.snapshot = {
      ...client.snapshot,
      items: history,
      ...(signedOut
        ? {
            agents: [
              create(AgentSchema, {
                id: "claude",
                agentAccounts: true,
                state: AgentState.SIGNED_OUT,
              }),
            ],
          }
        : {}),
      ...(reset ? { transcriptEpoch: new Uint8Array([0, 1]) } : {}),
      ...(projected
        ? {
            turnRecords: [
              create(TurnSchema, {
                id: "01",
                prompt: "Selected: West",
                sentId: durable,
                sender: client.snapshot.ownKey,
                start: BigInt(items.length),
              }),
            ],
          }
        : {}),
      ...(durable
        ? {
            unsent: [
              {
                cardReply: true,
                sentId: durable,
                id: "outgoing",
                session,
                status: projected ? ("uncertain" as const) : ("rejected" as const),
                text: "Selected: West",
                error: "Rejected",
              },
            ],
          }
        : {}),
      itemOffsets: new Map(history.map((i, n) => [i.id, BigInt(n)])),
      queued: queueEntries.length,
      queueStarting: queued,
      queueEntries,
    };
    state.set(client.snapshot);
  };
  // Deliver mirror changes on a later tick without pressing a fixture button.
  const request = (kind?: "permission" | "questions") => {
    setTimeout(() => {
      client.snapshot.requests = kind
        ? [
            create(RequestSchema, {
              id: "review",
              sessionId: session,
              kind:
                kind === "permission"
                  ? {
                      case: "permission",
                      value: {
                        title: "Check the release",
                        tool: "shell",
                        options: [
                          { id: "allow", label: "Allow once", kind: OptionKind.ALLOW_ONCE },
                          { id: "deny", label: "Deny", kind: OptionKind.REJECT },
                        ],
                      },
                    }
                  : {
                      case: "questions",
                      value: { questions: [{ id: "when", text: "When to release?", other: true }] },
                    },
            }),
          ]
        : [];
      sync();
    }, 10);
  };
  keymap.bind(
    {
      "mod+shift+2": () => request("permission"),
      "mod+shift+3": () => request("questions"),
      "mod+shift+1": () => request(),
    },
    { when: "always", overFocused: true },
  );
  const show = (scene: string) => {
    if (scene === "rebind") {
      items = [...items, ...rebind()];
      history = items;
    }
    if (scene === "delete") history = [...items, ...rebind("delete")];
    if (scene === "projected") projected = true;
    if (scene === "reset") reset = true;
    if (scene === "answer") remote = key;
    if (scene === "other") {
      history = items;
      remote = "different:region";
    }
    if (scene === "history") history = [...items, user("east", "Selected: East")];
    if (scene === "missing") history = [user("other", "A later question")];
    if (scene === "far" || scene === "near")
      history = [
        ...items,
        ...Array.from({ length: scene === "far" ? 110 : 8 }, (_, n) =>
          user(`later-${n}`, `A later question ${n}`),
        ),
      ];
    sync();
  };
  void (async () => {
    languagePreference.set("en");
    const mode = await Storage.getItem("mode");
    switchWithQueue = mode === "switch";
    const switchUpload = mode === "switch-upload";
    const accountSwitch = switchWithQueue || switchUpload;
    if (mode === "signedOut") {
      signedOut = true;
      actions.unlock = () => {
        signedOut = false;
        client.snapshot.agents = [
          create(AgentSchema, { id: "claude", agentAccounts: true, state: AgentState.READY }),
        ];
        sync();
      };
    }
    if (["edit", "shared", "signedOut", "rejected"].includes(mode ?? "")) {
      items = content(true, mode === "shared");
      history = items;
    }
    if (mode === "durable") durable = receipt(key);
    if (mode === "upload")
      actions.tail = () => {
        history = content(true, false, "region", "West", true);
        client.snapshot.transcriptBase = 4n;
        client.snapshot.moreHistory = true;
        sync();
      };
    const fixture = await paired([
      machine(41, { [session]: "Region", ...(switchWithQueue ? { away: "Other" } : {}) }),
    ]);
    client = fixture.client;
    const transport = client.network!.activeNode()!.remote;
    if (["resync", "two", "replay", "first", "page"].includes(mode ?? "")) {
      const connection = client.network!.activeNode()!.connection;
      items = content(true, mode === "replay", "region", mode === "two" ? "Confirm" : "West");
      if (mode === "replay") items.push(...rebind());
      if (mode === "two") items.push(...content(true, false, "second", "Confirm").slice(2));
      if (mode === "resync" || mode === "page") {
        const earlier = encode();
        let release!: () => void;
        const pending = new Promise<void>((resolve) => {
          release = resolve;
        });
        transport.readLog = async () => {
          await pending;
          return { epoch, offset: 0n, entries: earlier };
        };
        actions.older = () => {
          release();
          void client.loadEarlier();
        };
        actions.tail = () => {
          const base = BigInt(earlier.length);
          log!.reset?.(base, epoch);
          items = [
            user("later", "A later question"),
            ...(mode === "page" ? content(true, false, "region", "West", true).slice(2) : []),
          ];
          log!.entries(base, encode(), true);
        };
        actions.direct = () =>
          void sendCardReply(
            client,
            client.snapshot,
            "Selected: West",
            receipt("update:region"),
          ).then(
            () => Storage.setItem("attempt", "sent"),
            () => Storage.setItem("attempt", "blocked"),
          );
      }
      let offset = 0;
      const resetLog = (id = epoch) => {
        log!.reset?.(0n, id);
        offset = 0;
      };
      const batch = (end = items.length, done = true) => {
        log!.entries(BigInt(offset), encode().slice(offset, end), done);
        offset = end;
      };
      let live: Parameters<Remote["log"]>[1] | undefined;
      actions.offline = () => connection.setRemoteState("waiting");
      actions.online = () => {
        connection.setRemoteState("connected");
        live?.entries(0n, [], true);
      };
      actions.missing = () => {
        resetLog();
        batch(1, false);
      };
      actions.partial = () => batch(4, false);
      actions.other = () => batch();
      actions.reset = () => resetLog();
      actions.epoch = () => resetLog(new Uint8Array([8]));
      if (mode === "resync")
        actions.invalid = () => log!.entries(BigInt(offset), [new Uint8Array([255])], true);
      if (mode === "two") {
        const turns = toldMirror(),
          queue = toldMirror();
        const openMirror = transport.mirror.bind(transport);
        const sentId = receipt(key);
        const rows = [
          {
            id: "index",
            data: toBinary(
              QueueIndexSchema,
              create(QueueIndexSchema, {
                sent: [{ sentId, state: SentMessage_State.STARTED, turn: "02" }],
              }),
            ),
          },
        ];
        let released = false;
        Object.assign(queue.mirror, { rows: () => (released ? rows : []) });
        transport.mirror = (...args) => {
          if (args[0] === turnsCollection(session)) return turns.open(...args);
          if (args[0] === queueCollection(session)) return queue.open(...args);
          return openMirror(...args);
        };
        actions.reply = () => {
          turns.mirror.synced = queue.mirror.synced = false;
          resetLog();
          actions.online!();
          items.push(user("reply", "Selected: Confirm"));
          batch();
        };
        const publishTurn = (started: boolean) => {
          turns.mirror.synced = true;
          turns.say([
            {
              id: "02",
              data: toBinary(
                TurnSchema,
                create(TurnSchema, {
                  id: "02",
                  prompt: "Selected: Confirm",
                  sentId,
                  ...(started ? { start: 6n, startedMs: 1n, epoch } : {}),
                }),
              ),
            },
          ]);
        };
        actions.numbered = () => publishTurn(false);
        actions.turn = () => publishTurn(true);
        actions.queue = () => {
          released = queue.mirror.synced = true;
          queue.say(rows);
        };
        actions.direct = () =>
          void sendCardReply(client, client.snapshot, "Selected: Confirm", receipt(key)).then(
            () => Storage.setItem("attempt", "sent"),
            () => Storage.setItem("attempt", "blocked"),
          );
        actions.far = () => {
          items.push(...Array.from({ length: 110 }, (_, n) => user(`next-${n}`, `Next ${n}`)));
          batch();
        };
      }
      // The simulated connection does not replay its empty live log on reconnect.
      const follow = transport.log.bind(transport);
      transport.log = (name, observer, options) => {
        if (name === liveLog(session)) live = observer;
        if (name !== transcriptLog(session)) return follow(name, observer, options);
        log = observer;
        if (mode === "page") actions.tail!();
        else {
          resetLog();
          batch(items.length, mode !== "first");
        }
        return { close() {} } as ReturnType<Remote["log"]>;
      };
    }
    if (mode === "shared")
      actions.solo = () => {
        history = [...items, ...rebind("solo", "hide")];
        sync();
      };
    if (mode === "shared")
      for (const change of ["hidden", "replaced", "call", "unbound"])
        actions[change] = () => {
          history = [...items, ...rebind(change, change)];
          if (change === "unbound") items = history;
          sync();
        };
    if (accountSwitch) {
      Object.assign(client.network!.activeNode()!.sessions.get(session)!, {
        native: "existing",
        state: SessionState.IDLE,
      });
      let settle: ((error?: Error) => void) | undefined;
      client.setModel = ({ provider }) =>
        new Promise<void>((resolve, reject) => {
          settle = (error) => (error ? reject(error) : resolve());
          void Storage.setItem("target", provider);
        });
      if (switchWithQueue) {
        actions.away = () => client.open("away");
        actions.settings = () => settings.set(true);
        actions.back = () => {
          if (settings()) settings.set(false);
          else client.open(session);
        };
        actions.reject = () => settle?.(new Error("Account change rejected"));
        actions.unknown = () => settle?.(new Uncertain(new Uint8Array(16), "Lost reply"));
      } else {
        actions.release = () => finish?.();
        actions.complete = () => settle?.();
      }
    } else if (!actions.offline) {
      for (const scene of [
        "delete",
        "rebind",
        "projected",
        "reset",
        "answer",
        "other",
        "history",
        "missing",
        "far",
        "near",
      ])
        actions[scene] = () => show(scene);
      actions.release = () => finish?.();
    }
    client.open(session);
    await toldOn();
    if (accountSwitch) {
      client.snapshot.devices = [create(DeviceSchema, { key: client.snapshot.ownKey })];
      client.snapshot.agents = [
        create(AgentSchema, {
          id: "claude",
          name: "Claude",
          agentAccounts: true,
          agentAccountSwitch: true,
          state: AgentState.READY,
          models: [{ id: "", name: "Default" }],
        }),
      ];
      client.snapshot.providers = [
        create(ProviderSchema, {
          id: "work",
          name: "Work",
          agent: "claude",
          kind: ProviderKind.AGENT_ACCOUNT,
          local: true,
          state: AgentState.READY,
          accountModels: [{ id: "remote", name: "Work model" }],
        }),
      ];
    }
    const { networkId: network, nodeId: node } = client.snapshot;
    const { setItem } = Storage;
    const held = new Promise<void>((resolve) => {
      finish = resolve;
    });
    const queue = localSendsFor(client);
    let submissions = 0;
    let acceptReply: (() => void) | undefined;
    const replyAccepted = switchUpload
      ? new Promise<void>((resolve) => {
          acceptReply = resolve;
          actions.accept = () => resolve();
        })
      : undefined;
    Object.assign(transport, {
      writeBlob: async () => {
        await held;
        if (switchUpload) return "uploaded-file";
        throw new Error("Upload stopped");
      },
      resume: async (command: { payload: Uint8Array }) => {
        const { text } = fromBinary(SendMessageSchema, command.payload);
        if (switchUpload && text === "First") {
          await setItem("uploaded", "yes");
          return { accepted: true, result: new Uint8Array() };
        }
        await setItem("body", text);
        await setItem("submitted", String(++submissions));
        if (replyAccepted) await replyAccepted;
        return { accepted: true, result: new Uint8Array() };
      },
    });
    let fail = !log && !accountSwitch && mode !== "upload" && mode !== "edit" && mode !== "shared";
    Object.assign(Storage, {
      setItem: async (k: string, v: string) => {
        if (fail && k.startsWith("outbox:")) {
          fail = false;
          throw new Error("Outbox write failed");
        }
        return setItem(k, v);
      },
    });
    const unwatch = client.watch(sync);
    stop = () => {
      unwatch();
      Object.assign(Storage, { setItem });
      finish?.();
      acceptReply?.();
      void client.close();
      fixture.cluster.restore();
    };
    if (mode === "ordinary" || mode === "unverified" || mode === "rejected")
      queue.enqueue({
        network,
        node,
        session,
        sentId: receipt(key),
        cardReply: mode !== "ordinary",
        text: mode === "unverified" ? "Selected: West" : "Ordinary message",
        parts: [{ text: "Ordinary message" }],
        files: [],
        attachments: new Map(),
        steer: false,
        talk: false,
        send: async () => {
          if (mode === "unverified") throw new UnverifiedReply();
          throw new Error("Offline");
        },
      });
    if (mode === "upload" || switchUpload)
      queue.enqueue({
        network,
        node,
        session,
        text: "First",
        parts: [{ text: "First" }],
        files: [new File(["abc"], "a.txt")],
        attachments: new Map(),
        steer: false,
        talk: false,
        send: (m, owns) =>
          client.sendTo(session, m.text, m.files, false, m.node, undefined, m.id, owns),
        onFailed: () => {
          void setItem("released", "yes");
        },
      });
    await setItem("submitted", "0");
    await setItem("ready", "yes");
  })();
  return (
    <View class="flex-1 min-h-0 bg-background">
      <If when={Boolean(state())}>
        <View class="flex-row gap-1">
          <If when={Boolean(state()!.error)}>
            <Text testID="probe-error">{state()!.error}</Text>
          </If>
          <If when={state()!.moreHistory && state()!.replyHistoryReady}>
            <Text testID="probe-page">Page</Text>
          </If>
          <If when={!state()!.connected}>
            <Text testID="probe-offline">Offline</Text>
          </If>
          <Each of={Object.keys(actions)} key={(name) => name}>
            {(name) => (
              <Button size="xs" testID={name()} onPress={() => actions[name()]?.()}>
                {name()}
              </Button>
            )}
          </Each>
        </View>
        <If when={settings()} else={<Conversation client={client} snapshot={state()!} />}>
          <SettingsPage
            language="en"
            theme="system"
            onLanguageChange={() => {}}
            onThemeChange={() => {}}
          />
        </If>
      </If>
    </View>
  );
});
