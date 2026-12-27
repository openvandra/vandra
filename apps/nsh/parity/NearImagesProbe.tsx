import { create } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { ImageSchema } from "@vandra/app";
import { MessageScroller, Text } from "agentui/native";
import { mount, Storage, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { TranscriptMedia } from "../src/client/media.ts";
import { NearImages } from "../src/views/NearTranscriptImages.tsx";
import { TranscriptImages } from "../src/views/TranscriptMedia.tsx";

const picture = (blob: string, size = 4n) =>
  create(ImageSchema, {
    blob,
    size,
    mediaType: "image/png",
    width: 128,
    height: 128,
  });
const first = picture("first"),
  far = picture("far"),
  large = picture("large", 5n * 1024n * 1024n);
const reads: string[] = [];
const state = signal({});
const media = new TranscriptMedia(
  {
    readBlob: async (blob: string) => {
      reads.push(blob);
      void Storage.setItem("reads", JSON.stringify(reads));
      const data = Uint8Array.from(
        atob(
          "iVBORw0KGgoAAAANSUhEUgAAAIAAAACACAIAAABMXPacAAAA+UlEQVR4nO3RQQ0AIAzAwHlBLK7Qhow9ekkFNLk592mxWT+IBwBAOwAA2gEA0A4AgHYAALQDAKAdAADtAABoBwBAOwAA2gEA0A4AgHYAALQDAKAdAADtAABoBwBAOwAA2gEA0A4AgHYAALQDAKAdAADtAABoBwBAOwAA2gEA0A4AgHYAALQDAKAdAADtAABoBwBAOwAA2gEA0A4AgHYAALQDAKAdAADtAABoBwBAOwAA2gEA0A4AgHYAALQDAKAdAADtAABoBwBAOwAA2gEA0A4AgHYAALQDAKAdAADtAABoBwBAOwAA2gEA0A4AgHYAALQDAKAdAADtPq17BUdckkleAAAAAElFTkSuQmCC",
        ),
        (c) => c.charCodeAt(0),
      );
      return {
        size: data.length,
        stream: new ReadableStream({
          start(c) {
            c.enqueue(data);
            c.close();
          },
        }),
      };
    },
  } as unknown as Remote,
  () => {
    void Storage.setItem("states", JSON.stringify(media.states));
    state.set(
      Object.fromEntries(
        Object.entries(media.states).map(([id, value]) => [
          id,
          {
            src: value.src,
            status:
              value.status === "loaded"
                ? "done"
                : value.status === "loading"
                  ? "pending"
                  : "deferred",
          },
        ]),
      ),
    );
  },
);
media.setImages([first, far, large]);
mount(() => (
  <Window id="near-images" title="Synthetic near images">
    <NearImages.Provider value={{ near: (...args) => media.near(...args) }}>
      <MessageScroller
        initialEdge="start"
        keys={["long-turn"]}
        renderItem={() => (
          <View testID="long-turn" class="p-4 gap-4">
            <TranscriptImages
              images={[first]}
              media={state()}
              onLoadMedia={(blob) => void media.load(blob)}
            />
            <View style={{ height: 2400 }}>
              <Text>One long synthetic turn</Text>
            </View>
            <TranscriptImages
              images={[far, large]}
              media={state()}
              onLoadMedia={(blob) => void media.load(blob)}
            />
          </View>
        )}
      />
    </NearImages.Provider>
  </Window>
));
