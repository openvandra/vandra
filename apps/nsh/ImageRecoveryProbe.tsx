import { create } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import {
  ItemSchema,
  ToolCallSchema,
  ToolKind,
  ToolResultSchema,
  UserMessageSchema,
} from "@vandra/app";
import { Button } from "agentui/native";
import { cleanup, mount, signal, Text, View } from "nsh";
import { Window } from "nsh/desktop";
import { captureText, type LiveText } from "./src/client/live-text.ts";
import { TranscriptMedia } from "./src/client/media.ts";
import { collectTranscriptImages } from "./src/client/transcript-images.ts";
import { SessionView } from "./src/views/SessionView.tsx";
import { previewSource } from "./src/views/transcriptMedia.ts";

const PNG_BASE64 =
  "iVBORw0KGgoAAAANSUhEUgAAABAAAAAMCAYAAABr5z2BAAAAF0lEQVR4nGOwbvr2nxLMMGrAqAHDwwAAiikFn/Pc/8kAAAAASUVORK5CYII=";
const PNG_BYTES = Uint8Array.from(atob(PNG_BASE64), (c) => c.charCodeAt(0));

const liveResult = create(ItemSchema, {
  id: "r-live",
  kind: {
    case: "toolResult",
    value: create(ToolResultSchema, {
      callId: "live-show",
      running: true,
      output: JSON.stringify({
        shown: [
          {
            blob: "image/recovery/live-shot",
            name: "live-shot.png",
            type: "image/png",
            size: PNG_BYTES.byteLength,
            width: 160,
            height: 120,
          },
        ],
      }),
    }),
  },
});
captureText(liveResult, new Set<LiveText>());

const items = [
  create(ItemSchema, {
    id: "u-rec",
    kind: {
      case: "user",
      value: create(UserMessageSchema, { text: "Show the live capture." }),
    },
  }),
  create(ItemSchema, {
    id: "c-live",
    kind: {
      case: "toolCall",
      value: create(ToolCallSchema, {
        callId: "live-show",
        tool: "file_show",
        title: "file_show",
        kind: ToolKind.UNSPECIFIED,
      }),
    },
  }),
  liveResult,
];

mount(() => {
  const viewportHeight = signal(0);
  const connected = signal(true);
  const reads = signal(0);

  const makeMedia = () => {
    const remote = {
      readBlob: async () => {
        reads.set(reads() + 1);
        return {
          size: PNG_BYTES.byteLength,
          stream: new ReadableStream<Uint8Array>({
            start(controller) {
              controller.enqueue(PNG_BYTES);
              controller.close();
            },
          }),
        };
      },
    } as unknown as Remote;
    const next = new TranscriptMedia(remote);
    next.setImages(collectTranscriptImages(items, []));
    next.setConnected(connected());
    return next;
  };

  const media = signal(makeMedia());
  cleanup(() => media().close());

  const loadedCount = () =>
    Object.values(media().states).filter((state) => state.status === "loaded").length;

  return (
    <Window
      id="image-recovery"
      title="Image recovery probe"
      defaultSize={{ width: 900, height: 760 }}
    >
      <View class="flex-1 bg-background">
        <View class="flex-row gap-2 p-2">
          <Button testID="expand-viewport" onPress={() => viewportHeight.set(600)}>
            Expand viewport
          </Button>
          <Button testID="collapse-viewport" onPress={() => viewportHeight.set(0)}>
            Collapse viewport
          </Button>
          <Button
            testID="reconnect-replace"
            onPress={() => {
              media().close();
              connected.set(true);
              media.set(makeMedia());
            }}
          >
            Reconnect
          </Button>
          <Text testID="recovery-status">{`LOADED=${loadedCount()} READS=${reads()}`}</Text>
        </View>
        <View style={{ height: viewportHeight(), width: 860 }}>
          <SessionView
            items={items}
            liveIds={["r-live"]}
            media={(blob) => previewSource(media().states[blob])}
            mediaRevision={() => media()}
            onNearMedia={(blobs, watcher, visible, recover) =>
              media().near(blobs, watcher, visible, recover)
            }
            onLoadMedia={(blob) => void media().load(blob)}
            requests={[]}
            running
            connected={connected()}
            moreHistory={false}
            loadingHistory={false}
            historyLimited={false}
            onLoadEarlier={() => {}}
          />
        </View>
      </View>
    </Window>
  );
});
