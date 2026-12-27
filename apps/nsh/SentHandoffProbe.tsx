import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import { type CommandOutcome, Uncertain } from "@openvandra/keywire/state";
import {
  AgentSchema,
  AttachmentSchema,
  ItemSchema,
  QueuedMessageSchema,
  SentMessage_State,
  SentMessageSchema,
  SessionSchema,
  SessionState,
  TurnOutcomeSchema,
  TurnSchema,
} from "@vandra/app";
import { Button } from "agentui/native";
import { mount, Storage, signal, View } from "nsh";
import { Conversation } from "./src/Conversation.tsx";
import { NativeClient } from "./src/client/client.ts";
import { Drafts } from "./src/client/drafts.ts";
import { Outbox } from "./src/client/outbox.ts";
import { languagePreference } from "./src/language.ts";

mount(() => {
  languagePreference.set("en");
  const client = new NativeClient(undefined, new Drafts());
  const snapshot = client.snapshot;
  const session = create(SessionSchema, { id: "sample", agent: "agent" });
  const epoch = new Uint8Array([1]);
  const sender = "device";
  Object.assign(snapshot, {
    networkId: "net",
    nodeId: "node",
    selected: session.id,
    connected: true,
    sessionsReady: true,
    agents: [create(AgentSchema, { id: "agent", name: "Example" })],
    sessions: [session],
    transcriptEpoch: epoch,
    turnsReady: true,
    ownKey: sender,
  });
  const state = signal({ ...snapshot });
  const sync = () => state.set({ ...snapshot });
  let accept: (outcome: CommandOutcome) => void;
  let unknown: (error: Error) => void;
  const calls: string[] = [];
  const box = new Outbox(
    {
      watchPending: () => () => {},
      withdraw: () => {},
      resume: () =>
        new Promise<CommandOutcome>((resolve, reject) => {
          accept = resolve;
          unknown = reject;
          void Storage.setItem("calls", JSON.stringify(calls));
        }),
    },
    { read: async () => null, write: async () => {} },
    sender,
    () => {
      snapshot.unsent = box.list();
      sync();
    },
  );
  client.dismissMessage = (id) => box.dismiss(id);
  let sentId = "";
  let text = "";
  const files = [
    create(AttachmentSchema, {
      name: "pixel.png",
      blob: "upload/one",
      mediaType: "image/png",
      image: { blob: "image/turn", mediaType: "image/png" },
    }),
  ];
  client.sendTo = async (id, words, attached = [], steer, _node, _upload, token) => {
    text = words;
    sentId = token!;
    calls.push(sentId);
    void Storage.setItem("sizes", JSON.stringify(attached.map((file) => file.size)));
    await box.send(
      id,
      words,
      attached.map((file) => ({ name: file.name, blob: "upload/one" })),
      steer,
      sentId,
    );
  };
  const advance = (step: string) => {
    if (step === "Accept") return accept({ accepted: true });
    if (step === "Reject") return accept({ accepted: false, message: "Declined", code: "invalid" });
    if (step === "Unknown") return unknown(new Uncertain(new Uint8Array(16), "lost"));
    if (step === "Refresh") {
      snapshot.connected = !snapshot.connected;
      snapshot.items = [...snapshot.items];
      sync();
      return;
    }
    if (["Rewind", "Reset log", "Trim"].includes(step)) {
      if (step === "Rewind")
        snapshot.turnRecords = snapshot.turnRecords.map((turn) =>
          create(TurnSchema, { ...turn, rewound: true }),
        );
      if (step === "Reset log") snapshot.transcriptEpoch = new Uint8Array([2]);
      if (step === "Trim") snapshot.transcriptBase = 4n;
      snapshot.items = [];
      sync();
      return;
    }
    if (step === "Removed") {
      snapshot.sent = [
        create(SentMessageSchema, { sender, sentId, state: SentMessage_State.REMOVED }),
      ];
      snapshot.queueEntries = [];
      sync();
      return;
    }
    if (step === "Delayed session" || step === "Different live user") {
      session.turns = step === "Delayed session" ? 0n : 1n;
      session.state = step === "Delayed session" ? SessionState.IDLE : SessionState.RUNNING;
      snapshot.items = [
        create(ItemSchema, {
          id: "message",
          kind: {
            case: "user",
            value: {
              text: step === "Delayed session" ? text : "A different question",
              images:
                step === "Delayed session" ? [{ blob: "image/live", mediaType: "image/png" }] : [],
            },
          },
        }),
      ];
      snapshot.liveIds = ["message"];
      sync();
      return;
    }
    if (step === "Double") {
      session.turns = 2n;
      const first = snapshot.turnRecords[0];
      const second = create(TurnSchema, {
        id: "2",
        start: 1n,
        startedMs: 2n,
        epoch,
        prompt: text,
        sender,
        sentId,
        attachments: files.map((file) =>
          create(AttachmentSchema, {
            name: file.name,
            blob: file.blob,
            mediaType: file.mediaType,
            image: { blob: "image/second", mediaType: "image/png" },
          }),
        ),
      });
      snapshot.turnRecords = [
        create(TurnSchema, { ...first, end: 1n, outcome: create(TurnOutcomeSchema) }),
        second,
      ];
      snapshot.items = [...snapshot.items, { ...snapshot.items[0], id: "again" }];
      snapshot.itemOffsets = new Map([
        ["message", 0n],
        ["again", 1n],
      ]);
      snapshot.attachments = { message: files, again: second.attachments };
      sync();
      return;
    }
    if (["Steering", "Steered", "Follow", "After unknown"].includes(step)) {
      session.turns = 1n;
      session.state = SessionState.RUNNING;
      const receipt = create(SentMessageSchema, {
        sender,
        sentId,
        state: step === "Steering" ? SentMessage_State.UNCONFIRMED : SentMessage_State.STEERED,
        turn: "1",
      });
      Object.assign(snapshot, {
        sent:
          step === "After unknown"
            ? [
                create(SentMessageSchema, {
                  sender: "another",
                  sentId: "unknown",
                  turn: "1",
                  state: SentMessage_State.UNCONFIRMED,
                }),
                receipt,
              ]
            : [receipt],
        turnRecords: [create(TurnSchema, { id: "1", startedMs: 1n, epoch, prompt: "Earlier" })],
        items: [
          create(ItemSchema, { id: "first", kind: { case: "user", value: { text: "Earlier" } } }),
          ...(step === "Follow" || step === "After unknown"
            ? [
                create(ItemSchema, {
                  id: "extra",
                  kind: {
                    case: "user",
                    value: {
                      text,
                      steer: true,
                      images: [{ blob: "image/extra", mediaType: "image/png" }],
                    },
                  },
                }),
              ]
            : []),
        ],
        itemOffsets: new Map([
          ["first", 0n],
          ["extra", 1n],
        ]),
      });
      sync();
      void box.settle(session.id, [receipt]);
      return;
    }
    if (step === "Queued" || step === "Started") {
      const queued = step === "Queued";
      const receipt = create(SentMessageSchema, {
        sender,
        sentId,
        state: queued ? SentMessage_State.QUEUED : SentMessage_State.STARTED,
        turn: queued ? "" : "1",
      });
      Object.assign(snapshot, {
        sent: [receipt],
        queueEntries: queued
          ? [
              create(QueuedMessageSchema, {
                id: 1n,
                sentId,
                sender,
                text,
                attachments: files,
              }),
            ]
          : [],
      });
      sync();
      void box.settle(session.id, [receipt]);
      return;
    }
    session.state = SessionState.RUNNING;
    session.turns = 1n;
    const record = create(TurnSchema, {
      id: "1",
      startedMs: 1n,
      epoch,
      prompt: text,
      sender: step === "Other" ? "someone" : sender,
      sentId,
      attachments: files,
    });
    snapshot.turnRecords = step === "Early" ? [] : [record];
    snapshot.catchingUp = step === "Sync";
    snapshot.transcriptEpoch = snapshot.catchingUp ? new Uint8Array() : epoch;
    if (snapshot.catchingUp) {
      snapshot.items = [];
      snapshot.itemOffsets = new Map();
      snapshot.attachments = {};
      sync();
      return;
    }
    if (step !== "Prompt" && step !== "Other") {
      const live = step === "Live" || step === "Early";
      snapshot.items = [
        create(ItemSchema, {
          id: "message",
          kind: {
            case: "user",
            value: { text, images: [{ blob: "image/item", mediaType: "image/png" }] },
          },
        }),
      ];
      snapshot.liveIds = live ? ["message"] : [];
      snapshot.itemOffsets = live ? new Map() : new Map([["message", 0n]]);
      snapshot.attachments = live ? {} : { message: files };
    }
    sync();
  };
  return (
    <View class="flex-1 min-h-0 bg-background">
      <View class="flex-row flex-wrap">
        <Each
          of={[
            "Accept",
            "Reject",
            "Unknown",
            "Queued",
            "Started",
            "Prompt",
            "Sync",
            "Early",
            "Live",
            "History",
            "Refresh",
            "Double",
            "Other",
            "Steering",
            "Steered",
            "Follow",
            "Removed",
            "Rewind",
            "Reset log",
            "Trim",
            "After unknown",
            "Delayed session",
            "Different live user",
          ]}
        >
          {(step) => (
            <Button size="sm" onPress={() => advance(step())}>
              {step()}
            </Button>
          )}
        </Each>
      </View>
      <Conversation client={client} snapshot={state()} />
    </View>
  );
});
