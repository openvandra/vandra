import { create } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { ImageSchema } from "@vandra/app";
import { Button, MessageScroller, Text } from "agentui/native";
import { cleanup, mount, Storage, signal, View, type ViewRef } from "nsh";
import { Window } from "nsh/desktop";
import { installFakeClock } from "../src/client/blackhole-remote.ts";
import { TranscriptMedia } from "../src/client/media.ts";
import {
  type NearHandler,
  NearImages,
  NearTranscriptImages,
  previewGuard,
} from "../src/views/NearTranscriptImages.tsx";
import { previewSource, transcriptImages } from "../src/views/transcriptMedia.ts";

const picture = (blob: string) =>
  create(ImageSchema, { blob, mediaType: "image/png", size: 1024n });
const slow = ["a", "b", "c", "d", "e"];
const warm = Array.from({ length: 10 }, (_, i) => String(i));

mount(() => {
  const clock = installFakeClock();
  // Count new row deadlines separately from stream and delivery timers.
  const schedule = globalThis.setTimeout;
  let checks = 0;
  globalThis.setTimeout = ((fn: () => void, ms = 0) => {
    if (ms === 8500) checks++;
    return schedule(fn, ms);
  }) as typeof setTimeout;
  const reads: string[] = [];
  const online = signal(true);
  const shown = signal(false);
  const guards: ReturnType<typeof previewGuard>[] = [];
  let rows: string[][] = [];
  let viewport: ViewRef | undefined;
  let bindings = 0;
  const media = new TranscriptMedia({
    async readBlob(id: string) {
      reads.push(id);
      if (id === "bad") throw new Error("Missing file.");
      const delay = !warm.includes(id);
      const size = delay ? 256 * 1024 : 1;
      let timer: ReturnType<typeof setTimeout> | undefined;
      return {
        size,
        stream: new ReadableStream<Uint8Array>({
          start(c) {
            const send = () => {
              c.enqueue(new Uint8Array(size));
              c.close();
            };
            if (delay) timer = setTimeout(send, 9500);
            else send();
          },
          cancel() {
            if (timer !== undefined) clearTimeout(timer);
          },
        }),
      };
    },
  } as unknown as Remote);
  cleanup(() => {
    media.close();
    clock.restore();
  });
  const sources = signal(media.states);
  void Storage.getItem("mode").then((mode) => {
    rows =
      mode === "recover"
        ? [["bad", "kept"]]
        : mode === "missing"
          ? [["lost"]]
          : [slow.slice(0, 2), slow.slice(2, 4), slow.slice(4)];
    online.set(mode !== "offline");
    media.setConnected(online());
    media.setImages([...warm, "bad", "kept", ...slow].map(picture));
    sources.set(media.states);
    if (mode === "recover") {
      media.near(warm.slice(0, 8));
      media.near(warm.slice(8), {}, false);
    }
    shown.set(true);
  });
  let dropped = false;
  const releases = new Set<() => void>();
  const near: NearHandler = (ids, watcher, visible, recover) => {
    // Drop ordinary notifications for one row, and all notifications for another.
    if (dropped || ids.includes("lost") || (ids.includes("kept") && !recover)) return;
    bindings++;
    const release = media.near(ids, watcher, visible, recover);
    if (!release) return;
    releases.add(release);
    return () => {
      releases.delete(release);
      release();
    };
  };
  const context = { near, connected: online, scroller: 42, viewport: () => viewport };
  function Row(props: { ids: string[] }) {
    const images = props.ids.map(picture);
    const guard = previewGuard(() =>
      transcriptImages(
        images,
        (id) => previewSource(sources()[id]),
        () => {},
        "Picture",
        true,
      ),
    );
    guards.push(guard);
    cleanup(() => {
      guards.splice(guards.indexOf(guard), 1);
    });
    return (
      <NearTranscriptImages blobs={props.ids} guard={guard}>
        <Text>{props.ids.join(" ")}</Text>
      </NearTranscriptImages>
    );
  }
  let step = 0;
  const snapshot = async (ms: number) => {
    // Let the stream wrappers and encoding yields finish between batches.
    for (let elapsed = 0; elapsed < ms; elapsed += 500) await clock.advance(500);
    for (let i = 0; i < 10; i++) await clock.advance(0);
    const states = Object.fromEntries(
      guards.flatMap((guard) => guard.items().map((item) => [item.id, item.status])),
    );
    await Storage.setItem(
      "sample",
      JSON.stringify({
        step: ++step,
        states,
        opened: reads,
        bindings,
        checks,
        retryable: guards.flatMap((guard) =>
          guard
            .items()
            .filter((item) => item.status === "error" && item.hasLoadRequest)
            .map((item) => item.id),
        ),
        timers: clock.pendingTimers(),
        ...media.diagnostics(),
      }),
    );
  };
  return (
    <Window id="previews" title="Previews">
      <View class="flex-1">
        <View class="flex-row">
          <Button testID="sample" onPress={() => void snapshot(0)}>
            Sample
          </Button>
          <Button testID="renew" onPress={() => void snapshot(5000)}>
            Renew
          </Button>
          <Button testID="advance" onPress={() => void snapshot(9000)}>
            Advance
          </Button>
          <Button testID="minute" onPress={() => void snapshot(60000)}>
            Minute
          </Button>
          <Button
            testID="online"
            onPress={() => {
              online.set(true);
              media.setConnected(true);
            }}
          >
            Connect
          </Button>
          <Button
            testID="drop"
            onPress={() => {
              dropped = true;
              for (const release of releases) release();
            }}
          >
            Drop
          </Button>
          <Button
            testID="remove"
            onPress={() => {
              media.setImages([]);
              sources.set(media.states);
            }}
          >
            Remove
          </Button>
          <Button testID="hide" onPress={() => shown.set(false)}>
            Hide
          </Button>
          <Button
            testID="retry"
            onPress={() =>
              guards[0]?.retry("lost", (id) => {
                void media.load(id).catch(() => media.unavailable(id));
              })
            }
          >
            Retry
          </Button>
        </View>
        <NearImages.Provider value={context}>
          <View
            class="flex-1"
            ref={(ref) => {
              viewport = ref;
            }}
          >
            <If when={shown()}>
              <MessageScroller
                instance={42}
                initialEdge="start"
                keys={["pictures"]}
                renderItem={() => (
                  <View testID="pictures" class="gap-2">
                    <Each of={rows}>{(ids) => <Row ids={ids()} />}</Each>
                    <View style={{ height: 2200 }} />
                  </View>
                )}
              />
            </If>
          </View>
        </NearImages.Provider>
      </View>
    </Window>
  );
});
