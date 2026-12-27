import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import { Uncertain } from "@openvandra/keywire/state";
import {
  AgentSchema,
  type Dictation,
  type DictationChannel,
  ItemSchema,
  ProjectSchema,
  SessionSchema,
  SessionState,
  TurnSchema,
  UserMessageSchema,
} from "@vandra/app";
import { AgentApp, Button, type ComposerPart } from "agentui/native";
import { mount, platform, Storage, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { Conversation } from "./src/Conversation.tsx";
import { NativeClient } from "./src/client/client.ts";
import type { PcmCapture } from "./src/client/dictation.ts";
import { Drafts } from "./src/client/drafts.ts";
import { type Language, languagePreference } from "./src/language.ts";
import { ProjectComposer } from "./src/ProjectComposer.tsx";
import { NewConversationComposer } from "./src/views/NewConversationComposer.tsx";

const agent = create(AgentSchema, {
  id: "fake",
  name: "Synthetic agent",
  fork: true,
  models: [{ id: "", name: "Synthetic model", efforts: [{ id: "high", name: "High" }] }],
  permissions: [{ id: "ask", label: "Ask first" }],
});

const epoch = new Uint8Array([1]);
const s1Items = [
  create(ItemSchema, {
    id: "item-u1",
    kind: {
      case: "user",
      value: create(UserMessageSchema, { text: "Original message to edit" }),
    },
  }),
];
const s1Offsets = new Map<string, bigint>([["item-u1", 0n]]);
const s1Turns = [create(TurnSchema, { id: "turn-1", start: 0n, epoch })];

type Mode = "project" | "conversation" | "no-voice";

mount(() => {
  const ready = signal(false);
  const mode = signal<Mode>("project");
  const showResolve = signal(false);
  const showSwitch = signal(false);
  const drafts = new Drafts({ read: async () => null, write: async () => {} });
  const client = new NativeClient(undefined, drafts);

  let starts = 0;
  let stops = 0;
  let cancels = 0;
  let takes = 0;
  let allowStart: ((id: number) => void) | undefined;
  let rejectDeferredSend: ((err: Error) => void) | undefined;
  let resolveDeferredSend: (() => void) | undefined;
  let resolveRewind: (() => void) | undefined;
  let rewindMode: string | null = null;
  let keepMounted = false;
  const attempts: string[] = [];
  let frames = 0;
  let failStart = "";
  let slowStart = false;
  let rejectSend = false;
  let deferSend = false;
  let failRewind = false;
  let spoken = "Synthetic spoken words";
  const sent: { session: string; text: string; files: string[] }[] = [];
  const rewinds: { item: string; node?: string; session?: string }[] = [];

  const record = () => {
    void Storage.setItem("metrics", JSON.stringify({ starts, stops, cancels, rewinds, sent }));
  };

  const capture: PcmCapture = {
    start: async () => {
      starts += 1;
      record();
      if (failStart === "denied") throw new Error("Microphone permission was denied.");
      if (failStart === "missing") throw new Error("No microphone is available.");
      if (failStart === "yes") throw new Error("Synthetic mic unavailable");
      if (slowStart) {
        return await new Promise<number>((resolve) => {
          allowStart = (id) => {
            allowStart = undefined;
            resolve(id);
          };
        });
      }
      frames = 1;
      return ++takes;
    },
    next: async () => (frames-- > 0 ? "AAA=" : null),
    stop: async () => {
      stops += 1;
      record();
    },
    finish: async () => {},
  };

  Object.assign(client.snapshot, {
    phase: "paired",
    connected: true,
    networkId: "net1",
    networkName: "Synthetic",
    nodeId: "laptop",
    nodeName: "laptop",
    nodeOS: "macos",
    sessionsReady: true,
    queued: 0,
    agents: [agent],
    projects: [create(ProjectSchema, { path: "/laptop/app" })],
    sessions: [
      create(SessionSchema, {
        id: "s1",
        title: "Synthetic conversation",
        agent: "fake",
        effort: "high",
        cwd: "/laptop/app",
        state: SessionState.IDLE,
      }),
      create(SessionSchema, {
        id: "s2",
        title: "Second conversation",
        agent: "fake",
        effort: "high",
        cwd: "/laptop/app",
        state: SessionState.IDLE,
      }),
    ],
    selected: "s1",
    items: s1Items,
    itemOffsets: s1Offsets,
    turnRecords: s1Turns,
    transcriptEpoch: epoch,
  });

  const state = signal({ ...client.snapshot });
  const selectSession = (id: "s1" | "s2") => {
    client.snapshot.selected = id;
    client.snapshot.items = id === "s1" ? s1Items : [];
    client.snapshot.itemOffsets = id === "s1" ? s1Offsets : new Map();
    client.snapshot.turnRecords = id === "s1" ? s1Turns : [];
    state.set({ ...client.snapshot });
  };

  let creations = 0;
  client.creation.create = async () => {
    const id = `made-${++creations}`;
    client.creation.snapshot = { session: id };
    return id;
  };
  client.rewindForEdit = async (item, node, session) => {
    if (failRewind) throw new Error("Synthetic rewind failed");
    rewinds.push({ item, node, session });
    record();
    if (rewindMode === "hold")
      await new Promise<void>((resolve) => {
        resolveRewind = resolve;
      });
    if (rewindMode === "unknown") throw new Uncertain(new Uint8Array(16), "Rewind timed out");
  };
  client.dictate = async (): Promise<DictationChannel> => {
    let ended!: () => void;
    const done = new Promise<void>((resolve) => {
      ended = resolve;
    });
    let delivered = false;
    let abandoned = false;
    return {
      send: async () => {},
      end: async () => ended(),
      abandon: () => {
        if (!abandoned) {
          abandoned = true;
          cancels += 1;
          record();
        }
        ended();
      },
      next: async () => {
        await done;
        if (abandoned || delivered) return null;
        delivered = true;
        return { $typeName: "vandra.app.v1.Dictation", text: spoken, interim: "" } as Dictation;
      },
    };
  };
  client.sendTo = async (id, text, sendFiles = [], _steer, _node, _upload, sentId) => {
    attempts.push(sentId ?? "");
    void Storage.setItem("attempts", JSON.stringify(attempts));
    if (deferSend) {
      await new Promise<void>((resolve, reject) => {
        resolveDeferredSend = resolve;
        rejectDeferredSend = (err) => {
          rejectDeferredSend = undefined;
          reject(err);
        };
      });
    }
    if (rejectSend) throw new Error("Synthetic send rejected");
    sent.push({ session: id, text, files: sendFiles.map((file) => file.name) });
    record();
  };

  const noVoiceValue = signal<ComposerPart[]>([{ text: "Existing draft" }]);

  void (async () => {
    const m = ((await Storage.getItem("mode")) as Mode | null) ?? "project";
    const lang = ((await Storage.getItem("lang")) as Language | null) ?? "en";
    failStart = (await Storage.getItem("fail-start")) ?? "";
    slowStart = (await Storage.getItem("slow-start")) === "yes";
    rejectSend = (await Storage.getItem("reject-send")) === "yes";
    deferSend = (await Storage.getItem("defer-send")) === "yes";
    failRewind = (await Storage.getItem("fail-rewind")) === "yes";
    rewindMode = await Storage.getItem("rewind");
    keepMounted = (await Storage.getItem("keep-mounted")) === "yes";
    const empty = (await Storage.getItem("empty")) === "yes";
    spoken = (await Storage.getItem("spoken")) || "Synthetic spoken words";
    languagePreference.set(lang);
    mode.set(m);
    showResolve.set(slowStart);
    showSwitch.set(deferSend || !!rewindMode || rejectSend);

    if (!empty) {
      const file = new File(["synthetic"], "note.txt", { type: "text/plain" });
      const seed: ComposerPart[] = [
        { text: "Existing draft" },
        { attachment: { id: "a1", name: "note.txt", mime: "text/plain" } },
      ];
      const seedFiles = new Map([["a1", file]]);
      if (m === "project") {
        drafts.keep("net1/hold-draft", seed, seedFiles);
      } else if (m === "conversation") {
        drafts.keep("net1/laptop/s1", seed, seedFiles);
      }
    }
    record();
    ready.set(true);
  })();

  const body = () => (
    <View class="flex-1 min-h-0 bg-background">
      <If when={ready()}>
        <If when={showResolve()}>
          <Button
            testID="resolve-start"
            onPress={() => {
              slowStart = false;
              frames = 1;
              allowStart?.(++takes);
            }}
          >
            Resolve start
          </Button>
        </If>
        <If when={showSwitch()}>
          <View class="flex-row flex-wrap gap-1">
            <Button
              testID="forget"
              onPress={async () => {
                await client.forget();
                state.set({ ...client.snapshot });
                await Storage.setItem("forgotten", "yes");
              }}
            >
              Forget
            </Button>
            <Button
              testID="inspect"
              onPress={() => {
                const key = mode() === "conversation" ? "net1/laptop/s1" : "net1/hold-draft";
                void Storage.setItem("kept", JSON.stringify(drafts.take(key)?.value ?? []));
              }}
            >
              Inspect
            </Button>
            <Button testID="switch-s2" onPress={() => selectSession("s2")}>
              Switch s2
            </Button>
            <Button testID="switch-s1" onPress={() => selectSession("s1")}>
              Switch s1
            </Button>
            <Button
              testID="reject-send"
              onPress={() => rejectDeferredSend?.(new Error("Synthetic deferred send rejected"))}
            >
              Reject send
            </Button>
            <Button testID="release" onPress={() => (resolveRewind ?? resolveDeferredSend)?.()}>
              Release
            </Button>
            <Button
              testID="unknown-send"
              onPress={() => rejectDeferredSend?.(new Uncertain(new Uint8Array(16), "Lost reply"))}
            >
              Unknown
            </Button>
          </View>
        </If>
        <If when={mode() === "project"}>
          <View class="flex-1 justify-end p-4">
            <ProjectComposer
              client={client}
              state={state()}
              prepare={async () => "/laptop/app"}
              project="/laptop/app"
              draft="hold-draft"
              disabled={false}
              onSession={(id) => {
                void Storage.setItem("opened", id);
              }}
              capture={capture}
            />
          </View>
        </If>
        <If when={mode() === "conversation"}>
          <View class="flex-1 min-h-0">
            <AgentApp>
              <Each of={[keepMounted ? "fixed" : state().selected]} key={(id) => id}>
                {() => <Conversation client={client} capture={capture} snapshot={state()} />}
              </Each>
            </AgentApp>
          </View>
        </If>
        <If when={mode() === "no-voice"}>
          <View class="flex-1 justify-end p-4">
            <NewConversationComposer
              value={noVoiceValue()}
              onValueChange={noVoiceValue.set}
              status="ready"
              onSubmit={(parts) => {
                sent.push({
                  session: "none",
                  text: parts.map((p) => p.text ?? "").join(""),
                  files: [],
                });
                record();
              }}
            />
          </View>
        </If>
      </If>
    </View>
  );

  if (platform.os === "macos") {
    return (
      <Window id="hold-talk-probe" title="Hold talk probe">
        {body()}
      </Window>
    );
  }
  return body();
});
