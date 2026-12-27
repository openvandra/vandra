import { create } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import {
  ItemSchema,
  SessionSchema,
  SessionState,
  ToolCallSchema,
  ToolKind,
  ToolResultSchema,
  UserMessageSchema,
} from "@vandra/app";
import { type MediaItem, MediaViewer } from "agentui/native";
import { computed, mount, signal, Text, View } from "nsh";
import { Window } from "nsh/desktop";
import { TranscriptMedia } from "./src/client/media.ts";
import { collectTranscriptImages } from "./src/client/transcript-images.ts";
import { OpenTranscriptImage } from "./src/views/OpenTranscriptImage.ts";
import { SessionView } from "./src/views/SessionView.tsx";
import type { TranscriptMediaState } from "./src/views/transcriptMedia.ts";

// Synthetic PNG shared with the sent photo fixture.
const PNG_BASE64 =
  "iVBORw0KGgoAAAANSUhEUgAAACAAAAAgCAIAAAD8GO2jAAAAhklEQVR4nO3R2w2AIBBE0S3NcqzDMq3CDpTEH4P7msXVSEjmU+4JSNs8pY4G8BtgX5cUoHTvewxg66ghAkodMnoFzLrf6PWJ3gB0w1k3AMnw123gKkFdGAiPAreOAElMaVLjP1TS5xigkak6IhBg2IIBOBnlrAtQGPMUAFSM83sYQDeA74EDDwmMiM7+ONUAAAAASUVORK5CYII=";
const PNG_BYTES = Uint8Array.from(atob(PNG_BASE64), (c) => c.charCodeAt(0));

const session = create(SessionSchema, {
  id: "sess-shown-probe",
  title: "Shown images probe",
  agent: "claude",
  cwd: "/code/acme-web",
  state: SessionState.IDLE,
});

const items = [
  create(ItemSchema, {
    id: "u1",
    kind: {
      case: "user",
      value: create(UserMessageSchema, { text: "Show the chart and recording." }),
    },
  }),
  create(ItemSchema, {
    id: "c1",
    kind: {
      case: "toolCall",
      value: create(ToolCallSchema, {
        callId: "call-file-show",
        tool: "mcp__vandra__file_show",
        title: "file_show",
        kind: ToolKind.UNSPECIFIED,
      }),
    },
  }),
  create(ItemSchema, {
    id: "r1",
    kind: {
      case: "toolResult",
      value: create(ToolResultSchema, {
        callId: "call-file-show",
        output: JSON.stringify({
          shown: [
            {
              blob: "image/sess/shown/chart",
              name: "chart.png",
              type: "image/png",
              size: PNG_BYTES.byteLength,
              width: 120,
              height: 80,
            },
            {
              blob: "image/sess/shown/clip",
              name: "demo.mp4",
              type: "video/mp4",
              size: 4096,
            },
          ],
        }),
      }),
    },
  }),
  create(ItemSchema, {
    id: "c2",
    kind: {
      case: "toolCall",
      value: create(ToolCallSchema, {
        callId: "call-turn-show",
        tool: "turn_show",
        title: "turn_show",
        kind: ToolKind.UNSPECIFIED,
      }),
    },
  }),
  create(ItemSchema, {
    id: "r2",
    kind: {
      case: "toolResult",
      value: create(ToolResultSchema, {
        callId: "call-turn-show",
        output: JSON.stringify({
          shown: [
            {
              blob: "image/sess/shown/legacy-turn",
              name: "legacy-turn.png",
              type: "image/png",
              size: PNG_BYTES.byteLength,
              width: 120,
              height: 80,
            },
          ],
        }),
      }),
    },
  }),
  create(ItemSchema, {
    id: "c3",
    kind: {
      case: "toolCall",
      value: create(ToolCallSchema, {
        callId: "call-show-files",
        tool: "mcp__vandra__show_files",
        title: "show_files",
        kind: ToolKind.UNSPECIFIED,
      }),
    },
  }),
  create(ItemSchema, {
    id: "r3",
    kind: {
      case: "toolResult",
      value: create(ToolResultSchema, {
        callId: "call-show-files",
        output: JSON.stringify({
          shown: [
            {
              blob: "image/sess/shown/legacy-files",
              name: "legacy-files.png",
              type: "image/png",
              size: PNG_BYTES.byteLength,
              width: 120,
              height: 80,
            },
          ],
        }),
      }),
    },
  }),
];

mount(() => {
  const tick = signal(0);
  const opened = signal<MediaItem | undefined>(undefined);
  const downloaded = signal("");

  const remote = {
    readBlob: async () => ({
      size: PNG_BYTES.byteLength,
      stream: new ReadableStream<Uint8Array>({
        start(controller) {
          controller.enqueue(PNG_BYTES);
          controller.close();
        },
      }),
    }),
  } as unknown as Remote;

  const transcriptMedia = new TranscriptMedia(remote, () => tick.set(tick() + 1));
  transcriptMedia.setImages(collectTranscriptImages(items, []));

  const mediaState = computed<TranscriptMediaState>(() => {
    tick();
    return Object.fromEntries(
      Object.entries(transcriptMedia.states).map(([blob, state]) => [
        blob,
        {
          src: state.src,
          status:
            state.status === "loaded"
              ? "done"
              : state.status === "loading"
                ? "pending"
                : state.status === "unavailable"
                  ? "error"
                  : "deferred",
        },
      ]),
    );
  });

  const loadedCount = computed(() => {
    tick();
    return Object.values(transcriptMedia.states).filter((s) => s.status === "loaded").length;
  });

  return (
    <Window id="shown-images-probe" title="Shown images probe">
      <OpenTranscriptImage.Provider value={(image) => opened.set(image)}>
        <View class="flex-1 min-h-0 bg-background">
          <View class="flex-row gap-3 px-4 py-1">
            <Text testID="loaded-count">{`LOADED=${loadedCount()}`}</Text>
            <Text testID="downloaded-file">{`DOWNLOADED=${downloaded()}`}</Text>
            <Text testID="opened-title">{`OPENED=${String(opened()?.alt || opened()?.title || "")}`}</Text>
          </View>
          <If
            when={opened()}
            else={
              <SessionView
                session={session}
                items={items}
                liveIds={[]}
                catchingUp={false}
                attachments={{}}
                media={mediaState()}
                onNearMedia={(...args) => transcriptMedia.near(...args)}
                onLoadMedia={(blob) => void transcriptMedia.load(blob)}
                onDownloadFile={(file) => downloaded.set(file.name)}
                requests={[]}
                running={false}
                connected
                moreHistory={false}
                loadingHistory={false}
                historyLimited={false}
                onLoadEarlier={() => {}}
              />
            }
          >
            <MediaViewer
              title={String(opened()?.title || opened()?.alt || "Image")}
              src={opened()?.src ?? undefined}
              width={opened()?.width}
              height={opened()?.height}
            />
          </If>
        </View>
      </OpenTranscriptImage.Provider>
    </Window>
  );
});
