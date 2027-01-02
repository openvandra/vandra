import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import {
  AgentSchema,
  AttachmentSchema,
  ImageSchema,
  ItemSchema,
  SessionSchema,
  SessionState,
  TurnSchema,
} from "@vandra/app";
import { Button } from "agentui/native";
import { mount, Storage, signal, View } from "nsh";
import { Conversation } from "./src/Conversation.tsx";
import { NativeClient } from "./src/client/client.ts";
import { Drafts } from "./src/client/drafts.ts";
import { languagePreference } from "./src/language.ts";

const png = [
  "iVBORw0KGgoAAAANSUhEUgAAACAAAAAgCAIAAAD8GO2jAAAAhklEQVR4nO3R2w2AIBBE0S3NcqzDMq3CDpTEH4P7msXVSEjmU+4JSNs8pY4G8BtgX5cUoHTvewxg66ghAkodMnoFzLrf6PWJ3gB0w1k3AMnw123gKkFdGAiPAreOAElMaVLjP1TS5xigkak6IhBg2IIBOBnlrAtQGPMUAFSM83sYQDeA74EDDwmMiM7+ONUAAAAASUVORK5CYII=",
  "iVBORw0KGgoAAAANSUhEUgAAACAAAAAgCAIAAAD8GO2jAAAAhUlEQVR4nO3Ryw2AIBBF0SnG1lzYk33RjiRuDM7vDY5GQvKWck9AWtY9dTSB3wBbKSlA7d73GMDWUUMElDpkjAqYdb8x6hO9AeiGs24AkuGv28BVgrowEB4Fbh0BkpjapM5/qKTPMUAn03REIMCwBQNwMspZF6Aw5ikAaBjn9zCAbgLfAwfEDAjPjE3SKAAAAABJRU5ErkJggg==",
];
const doc = `report-${"December-".repeat(16)}final.pdf`;
const pictures = png.map((_, i) =>
  create(AttachmentSchema, {
    name: `sample-${"1234567890".repeat(6)}-${i}.png`,
    blob: `upload/${i}`,
    image: { blob: `image/sample/turn/1/${i}`, mediaType: "image/png" },
  }),
);
const images = png.map((_, i) =>
  create(ImageSchema, { blob: `image/sample/user/${i}`, mediaType: "image/png" }),
);
const user = (id: string, text: string, photos = images) =>
  create(ItemSchema, { id, kind: { case: "user", value: { text, images: photos } } });
const media = Object.fromEntries(
  [...pictures.map((file) => file.image!), ...images].map(({ blob }, i) => [
    blob,
    { status: "loaded" as const, src: `data:image/png;base64,${png[i % 2]}` },
  ]),
);

mount(() => {
  languagePreference.set("en");
  const client = new NativeClient(undefined, new Drafts());
  const ready = signal(false);
  const epoch = new Uint8Array([1]);
  const state = signal({ ...client.snapshot });
  const session = create(SessionSchema, {
    id: "sample",
    agent: "agent",
    state: SessionState.RUNNING,
    turns: 1n,
  });
  Object.assign(client.snapshot, {
    networkId: "net",
    nodeId: "node",
    connected: true,
    sessionsReady: true,
    agents: [create(AgentSchema, { id: "agent", name: "Example" })],
    selected: session.id,
    sessions: [session],
    transcriptEpoch: epoch,
    turnsReady: true,
    media,
  });
  const show = (mode: string) => {
    const mixed = mode === "mixed";
    const bare = mode === "bare";
    const prompt = mode === "prompt";
    const files = mixed
      ? [
          ...pictures,
          create(AttachmentSchema, { name: doc }),
          create(AttachmentSchema, { name: "guide.pdf" }),
        ]
      : pictures;
    const items = prompt
      ? []
      : bare
        ? [user("a", "  ", images.slice(0, 1)), user("b", "Next", [])]
        : [user("a", mixed ? "Review the samples" : "")];
    const next: typeof client.snapshot = {
      ...client.snapshot,
      items,
      itemOffsets: new Map(items.map((it, i) => [it.id, BigInt(i)])),
      attachments: bare || prompt ? {} : { a: files },
      turnRecords: bare
        ? []
        : [
            create(TurnSchema, {
              id: "1",
              start: 0n,
              startedMs: BigInt(Date.now() - 18000),
              epoch,
              attachments: files,
            }),
          ],
    };
    Object.assign(client.snapshot, next);
    state.set(next);
  };
  client.sendTo = () => new Promise<void>(() => {});
  void Storage.getItem("mode").then((mode) => {
    if (mode === "upload") {
      session.state = SessionState.IDLE;
      const files = png.map(
        (data, index) =>
          new File([Uint8Array.from(atob(data), (ch) => ch.charCodeAt(0))], pictures[index].name, {
            type: "image/png",
          }),
      );
      client.drafts.keep(
        "net/node/sample",
        files.map((file, i) => ({
          attachment: { id: String(i), name: file.name, mime: file.type },
        })),
        new Map(files.map((file, i) => [String(i), file])),
      );
      state.set({ ...client.snapshot });
      ready.set(true);
      return;
    }
    show(mode ?? "history");
    ready.set(true);
  });
  return (
    <View class="flex-1 min-h-0 bg-background">
      <View class="flex-row justify-center">
        <Button onPress={() => show("history")}>Photos</Button>
        <Button onPress={() => show("mixed")}>Files</Button>
        <Button onPress={() => show("prompt")}>Prompt</Button>
      </View>
      <If when={ready()}>
        <Conversation client={client} snapshot={state()} />
      </If>
    </View>
  );
});
