import { create, toBinary } from "@bufbuild/protobuf";
import { Uncertain } from "@openvandra/keywire/state";
import {
  AgentSchema,
  type BrowserMedia,
  BrowserMediaSchema,
  BrowserState,
  DeviceSchema,
  DirectoriesSchema,
  ExitGrantSchema,
  ExitParticipationSchema,
  ItemSchema,
  PasswordSchema,
  SessionSchema,
  SessionState,
  TurnSchema,
  UPDATE,
  UpdateSchema,
  UpdateState,
} from "@vandra/app";
import { Button, Field, FieldDialog, FieldLabel, Input, Text } from "agentui/native";
import { mount, Storage, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { AddProject } from "./src/AddProject.tsx";
import { AnonymousWorkspace } from "./src/AnonymousWorkspace.tsx";
import { BrowserPage } from "./src/BrowserPage.tsx";
import { Conversation } from "./src/Conversation.tsx";
import { AccountSwitches } from "./src/client/account-switches.ts";
import type { AnonymousShares } from "./src/client/anonymous.ts";
import { createBlackholeRemote } from "./src/client/blackhole-remote.ts";
import type { NativeBrowser } from "./src/client/browser.ts";
import type { NativeClient, Snapshot } from "./src/client/client.ts";
import { Drafts } from "./src/client/drafts.ts";
import { NetworkSettingsClient } from "./src/client/network-settings.ts";
import { NetworkSettings } from "./src/NetworkSettings.tsx";
import { NetworkTitle } from "./src/NetworkTitle.tsx";
import { DevicesPage } from "./src/views/DevicesPage.tsx";
import { ExitSettings } from "./src/views/ExitSettings.tsx";
import { LendingSettings } from "./src/views/LendingSettings.tsx";
import { PasswordPage } from "./src/views/PasswordPage.tsx";

type Scene =
  | "devices"
  | "add-project"
  | "network-title"
  | "browser-media"
  | "conversation"
  | "password"
  | "lending"
  | "exits"
  | "updates"
  | "anonymous"
  | "rename-session";

const record = (key: string, value: string) => {
  void Storage.setItem(key, value);
};

// Reusable never-resolving promise for blackhole UI verification.
const never = <T = void>() => new Promise<T>(() => {});

const devices = [
  create(DeviceSchema, { key: "dev-a", name: "Laptop", os: "darwin", online: true }),
  create(DeviceSchema, { key: "dev-b", name: "Tablet", os: "ios", online: true }),
];

const folderClient = {
  listFolders: async (typed: string) =>
    create(DirectoriesSchema, {
      path: typed || "/work/sample",
      home: "/work/sample",
      dirs: [{ name: "notes" }, { name: "app" }],
    }),
  addProject: (path: string) => {
    record("add-project-called", path);
    return never<string>();
  },
} as unknown as NativeClient;

function makeFakeBrowser() {
  const listeners = new Set<(snap: NativeBrowser["snapshot"]) => void>();
  let media: { tab: string; request: BrowserMedia } | undefined = {
    tab: "tab-1",
    request: create(BrowserMediaSchema, {
      ask: "ask-1",
      askAudio: true,
      askVideo: false,
      sendAudio: true,
    }),
  };
  let snap: NativeBrowser["snapshot"] = {
    tabs: [
      {
        id: "tab-1",
        pages: [{ title: "Example", url: "https://example.com/" }],
        index: 0,
      },
    ],
    active: "tab-1",
    error: "",
    installation: { $typeName: "vandra.app.v1.Browser", state: BrowserState.FOUND } as never,
    media,
  };
  const emit = () => {
    for (const fn of listeners) fn(snap);
  };
  let mediaAnswerCount = 0;
  const client = {
    get snapshot() {
      return snap;
    },
    watch(fn: (s: NativeBrowser["snapshot"]) => void) {
      listeners.add(fn);
      fn(snap);
      return () => listeners.delete(fn);
    },
    select() {},
    quality() {},
    installation: async () => {},
    newTab() {},
    console() {},
    layout() {},
    navigate: async () => {},
    reload: async () => {},
    copy: async () => undefined,
    input: async () => {},
    adoptCurrentTabs() {},
    answerMedia(audio?: File | "device", video?: File | "device", signal?: AbortSignal) {
      mediaAnswerCount++;
      const mode = audio || video ? "allow" : "block";
      record("media-answer-mode", mode);
      record("media-answers", String(mediaAnswerCount));
      signal?.addEventListener("abort", () => record("media-aborted", mode));
      if (media?.request.ask === "ask-2" && mode === "allow")
        throw new Uncertain(new Uint8Array(), "Media answer unknown");
      return never<void>();
    },
  } as unknown as NativeBrowser;

  const resetAsk = (askId: string) => {
    media = {
      tab: "tab-1",
      request: create(BrowserMediaSchema, {
        ask: askId,
        askAudio: true,
        askVideo: false,
      }),
    };
    snap = { ...snap, media };
    emit();
  };
  return { client, resetAsk };
}

function makeConversationFixture() {
  const agent = create(AgentSchema, {
    id: "agent-1",
    name: "Sample",
    permissions: [
      { id: "ask", label: "Ask", description: "" },
      { id: "full", label: "Full", description: "" },
    ],
    models: [{ id: "m1", name: "Model 1" }],
  });
  const session = create(SessionSchema, {
    id: "sess-1",
    title: "Sample chat",
    agent: "agent-1",
    state: SessionState.IDLE,
    permission: "ask",
    model: "m1",
  });
  const userItem = create(ItemSchema, {
    id: "item-1",
    kind: { case: "user", value: { text: "Hello world" } },
  });
  const turn = create(TurnSchema, {
    start: 0n,
    end: 1n,
    epoch: new Uint8Array([1]),
  });
  const snapshot: Snapshot = {
    phase: "paired",
    code: "",
    connected: true,
    mediaGeneration: 0,
    sidebarNodes: [],
    sessions: [session],
    agents: [agent],
    providers: [],
    offeredCommands: new Map(),
    usage: [],
    hoursStatus: "idle",
    hoursError: "",
    hoursFailed: 0,
    hoursSyncing: false,
    projectDefaults: new Map(),
    turnRecords: [turn],
    turnsReady: true,
    replyHistoryReady: true,
    itemOffsets: new Map([["item-1", 0n]]),
    transcriptEpoch: new Uint8Array([1]),
    transcriptBase: 0n,
    projects: [],
    devices,
    sessionCommands: new Map(),
    ownCommands: new Map(),
    providerCommands: new Map(),
    deviceCommands: new Map(),
    nodeId: "node-1",
    nodeResourceId: "node-res-1",
    machines: [{ node: "node-1", name: "Sample" }],
    networkId: "00112233445566778899aabbccddeeff",
    sessionsReady: true,
    nodeName: "Sample",
    nodeOS: "darwin",
    relays: [],
    topology: [],
    connections: new Map(),
    pairings: [],
    pairingCommands: new Map(),
    installations: new Map(),
    networkName: "Sample Net",
    ownKey: "dev-own",
    requests: [],
    selected: "sess-1",
    items: [userItem],
    liveIds: [],
    attachments: {},
    media: {},
    catchingUp: false,
    error: "",
    unsent: [],
    moreHistory: false,
    loadingHistory: false,
    historyLimited: false,
  };
  const client = {
    snapshot,
    accountSwitches: new AccountSwitches(),
    drafts: new Drafts(),
    mentions: {
      nodes: [],
      watch: () => () => {},
      close() {},
    },
    wantWrites() {},
    setScrollPosition() {},
    writesFor: () => "allowed",
    nearImages() {},
    loadImage: async () => {},
    loadEarlier: async () => false,
    downloadFile: () => never(),
    setModel: () => {
      record("conv-set-model", "true");
      return never();
    },
    setPermission: (level: string) => {
      record("conv-set-permission", level);
      return never();
    },
    setRouter: () => never(),
    fork: () => never(),
    compact: () => never(),
    stop: () => never(),
    rewindForEdit: async () => {
      throw new Uncertain(new Uint8Array(16).fill(3), "Rewind timed out");
    },
    checkSessionCommand: async () => {},
    abandonSessionCommand: () => true,
    findFiles: () => never(),
    sendTo: () => never(),
    unqueue: () => never(),
    editQueued: () => never(),
    reorderQueue: () => never(),
    recoverSession: () => never(),
  } as unknown as NativeClient;
  return { client, snapshot };
}

function makeUpdatesFixture() {
  const bh = createBlackholeRemote({
    mode: "blackhole",
    collections: {
      [UPDATE]: [
        {
          id: "update",
          data: toBinary(
            UpdateSchema,
            create(UpdateSchema, {
              version: "1.0.0",
              available: "1.1.0",
              state: UpdateState.IDLE,
              autoCheck: true,
            }),
          ),
        },
      ],
    },
  });
  const origCmd = bh.remote.command.bind(bh.remote);
  bh.remote.command = ((name: string, payload?: Uint8Array, opts?: { signal?: AbortSignal }) => {
    if (name.includes("installUpdate") || name.includes("install_update"))
      record("update-install-called", "true");
    if (name.includes("checkUpdate") || name.includes("check_update"))
      record("update-check-called", "true");
    return origCmd(name, payload, opts);
  }) as typeof bh.remote.command;
  const networkSettings = new NetworkSettingsClient();
  networkSettings.attach(bh.remote, "node-1");
  const { snapshot } = makeConversationFixture();
  const client = {
    networkSettings,
    remoteForNode: () => bh.remote,
    entryNodeKey: snapshot.nodeId,
  } as unknown as NativeClient;
  return { client, snapshot, bh };
}

const fakeAnonymousStore = Promise.resolve({
  load: async () => {},
  list: () => [{ id: "anon-1", name: "Sam", title: "Saved share" }],
  get: () => never(),
  remove: () => {
    record("anon-forget-called", "true");
    return never<void>();
  },
} as unknown as AnonymousShares);

mount(() => {
  const scene = signal<Scene>("devices");
  const otherClicks = signal(0);
  const addOpen = signal(false);
  const renameOpen = signal(false);
  const renameValue = signal("Sample chat");
  const renamePending = signal(false);
  const browser = makeFakeBrowser();
  const conv = makeConversationFixture();
  const updates = makeUpdatesFixture();
  const exitResolvers: (() => void)[] = [];
  const passwordResolvers: (() => void)[] = [];

  return (
    <Window id="lf-dialogs-probe" title="Dialogs probe">
      <View class="flex-1 bg-background p-3 gap-3">
        <View class="flex-row flex-wrap gap-1">
          <Button testID="tab-devices" size="sm" onPress={() => scene.set("devices")}>
            Devices
          </Button>
          <Button testID="tab-add-project" size="sm" onPress={() => scene.set("add-project")}>
            AddProject
          </Button>
          <Button testID="tab-network-title" size="sm" onPress={() => scene.set("network-title")}>
            NetworkTitle
          </Button>
          <Button testID="tab-browser-media" size="sm" onPress={() => scene.set("browser-media")}>
            BrowserMedia
          </Button>
          <Button testID="tab-conversation" size="sm" onPress={() => scene.set("conversation")}>
            Conversation
          </Button>
          <Button testID="tab-password" size="sm" onPress={() => scene.set("password")}>
            Password
          </Button>
          <Button testID="tab-lending" size="sm" onPress={() => scene.set("lending")}>
            Lending
          </Button>
          <Button testID="tab-exits" size="sm" onPress={() => scene.set("exits")}>
            Exits
          </Button>
          <Button testID="tab-updates" size="sm" onPress={() => scene.set("updates")}>
            Updates
          </Button>
          <Button testID="tab-anonymous" size="sm" onPress={() => scene.set("anonymous")}>
            Anonymous
          </Button>
          <Button testID="tab-rename-session" size="sm" onPress={() => scene.set("rename-session")}>
            RenameSession
          </Button>
          <Button
            testID="probe-other-btn"
            size="sm"
            variant="outline"
            onPress={() => {
              const next = otherClicks() + 1;
              otherClicks.set(next);
              record("other-clicks", String(next));
            }}
          >
            {`Other ${otherClicks()}`}
          </Button>
        </View>

        <If when={scene() === "devices"}>
          <DevicesPage
            devices={devices}
            ownKey="dev-own"
            onRename={(key, name) => {
              record("device-rename", `${key}:${name}`);
              return never();
            }}
            onRevoke={(key) => {
              record("device-revoke", key);
              return never();
            }}
            onKeep={(key) => {
              record("device-keep", key);
              return never();
            }}
          />
        </If>

        <If when={scene() === "add-project"}>
          <Button testID="open-add-project" onPress={() => addOpen.set(true)}>
            Open AddProject
          </Button>
          <If when={addOpen()}>
            <AddProject
              client={folderClient}
              node="node-1"
              nodeName="Sample"
              onClose={() => addOpen.set(false)}
            />
          </If>
        </If>

        <If when={scene() === "network-title"}>
          <NetworkTitle
            name="Sample Net"
            available
            onRename={(name) => {
              record("network-rename", name);
              return never();
            }}
          />
        </If>

        <If when={scene() === "browser-media"}>
          <View class="flex-1 min-h-0 gap-2">
            <Button testID="reset-media-ask" size="sm" onPress={() => browser.resetAsk("ask-2")}>
              Reset media ask
            </Button>
            <BrowserPage
              client={browser.client}
              microphone={{
                start: async () => {
                  record("microphone-start", "yes");
                  return 1;
                },
                next: () => never(),
                stop: async () => {},
              }}
            />
          </View>
        </If>

        <If when={scene() === "conversation"}>
          <View class="flex-1 min-h-0">
            <Conversation client={conv.client} snapshot={conv.snapshot} />
          </View>
        </If>

        <If when={scene() === "password"}>
          <View class="flex-1 min-h-0 gap-2">
            <Button
              testID="resolve-password"
              size="sm"
              variant="outline"
              onPress={() => {
                passwordResolvers.shift()?.();
              }}
            >
              Resolve password
            </Button>
            <PasswordPage
              password={create(PasswordSchema, { enabled: true })}
              onChange={(value) => {
                record("password-change", value === "" ? "cleared" : "set");
                record("password-last-value", value);
                return new Promise<void>((resolve) => {
                  passwordResolvers.push(resolve);
                });
              }}
            />
          </View>
        </If>

        <If when={scene() === "exits"}>
          <View class="gap-2">
            <Button
              testID="resolve-exit-add"
              size="sm"
              variant="outline"
              onPress={() => {
                exitResolvers.shift()?.();
              }}
            >
              Resolve exit add
            </Button>
            <ExitSettings
              exits={[]}
              statuses={[]}
              onAdd={(code, addresses) => {
                record("exit-add-last", `${code}|${addresses.join(",")}`);
                return new Promise<void>((resolve) => {
                  exitResolvers.push(resolve);
                });
              }}
            />
          </View>
        </If>

        <If when={scene() === "lending"}>
          <LendingSettings
            participation={create(ExitParticipationSchema, { off: false, fixed: false })}
            grants={[
              create(ExitGrantSchema, {
                id: new Uint8Array([1]),
                label: "Grant One",
                expiresMs: BigInt(Date.now() + 86_400_000),
                entries: [],
              }),
            ]}
            engines={[]}
            now={Date.now()}
            onParticipation={(off) => {
              record("lending-participation", String(off));
              return never();
            }}
            onRevoke={(id) => {
              record("lending-revoke", String(id[0]));
              return never();
            }}
          />
        </If>

        <If when={scene() === "updates"}>
          <NetworkSettings client={updates.client} state={updates.snapshot} page="updates" />
        </If>

        <If when={scene() === "anonymous"}>
          <AnonymousWorkspace
            store={fakeAnonymousStore}
            onBack={() => record("anon-back", "true")}
          />
        </If>

        <If when={scene() === "rename-session"}>
          <Button testID="open-rename-session" onPress={() => renameOpen.set(true)}>
            Rename conversation
          </Button>
          <FieldDialog
            open={renameOpen()}
            onOpenChange={({ open }) => {
              if (!open) renameOpen.set(false);
            }}
            title="Rename conversation"
            labels={{ save: "Rename", cancel: "Cancel" }}
            pending={renamePending()}
            canSave={!renamePending() && !!renameValue().trim()}
            onSave={() => {
              renamePending.set(true);
              record("session-rename", renameValue());
              void never();
            }}
          >
            <If when={renameOpen()}>
              <Field>
                <FieldLabel text="Title" />
                <Input
                  testID="conversation-title"
                  value={renameValue()}
                  onValueChange={(e) => renameValue.set(e.value)}
                />
              </Field>
            </If>
          </FieldDialog>
          <If when={renamePending() && !renameOpen()}>
            <Text>Rename still running in background</Text>
          </If>
        </If>
      </View>
    </Window>
  );
});
