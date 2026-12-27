import type { Image as TranscriptImage } from "@vandra/app";
import { Button, MediaGallery } from "agentui/native";
import { computed, View } from "nsh";
import { sharedText, t } from "./messages.ts";
import { NearImages, NearTranscriptImages, previewGuard } from "./NearTranscriptImages.tsx";
import { OpenTranscriptImage } from "./OpenTranscriptImage.ts";
import type { ShownMedia } from "./shownFiles.ts";
import { requestImage, type TranscriptMediaState, transcriptImages } from "./transcriptMedia.ts";

export function TranscriptImages(props: {
  images: readonly (TranscriptImage | ShownMedia)[];
  media?: TranscriptMediaState;
  onLoadMedia?: (blob: string) => void;
}) {
  const open = OpenTranscriptImage();
  const automatic = !!NearImages().near;
  // Measure a pair at a time. A long result must not pin an entire turn
  // when only its first row is visible.
  const rows = computed(() =>
    Array.from({ length: Math.ceil(props.images.length / 2) }, (_, i) =>
      props.images.slice(i * 2, i * 2 + 2),
    ),
  );
  return (
    <If when={props.images.length > 0}>
      <View class="gap-2">
        <Each of={rows()}>
          {(row) => {
            const guard = previewGuard(() =>
              transcriptImages(row(), props.media, props.onLoadMedia, t("media.image"), automatic),
            );
            const items = guard.items;
            return (
              <NearTranscriptImages
                guard={guard}
                blobs={row()
                  .map((image) => image.blob)
                  .filter(Boolean)}
              >
                <MediaGallery
                  items={items()}
                  layout="flow"
                  labels={{ pending: sharedText("image.loading") }}
                  hasOpen={!!open}
                  onOpen={({ index }) => open?.(items()[index])}
                  onLoadRequest={({ index }) => requestImage(items(), index, props.onLoadMedia)}
                />
                <Each of={items().filter((item) => item.status === "error" && item.hasLoadRequest)}>
                  {(failed) => (
                    <Button
                      size="sm"
                      variant="outline"
                      onPress={() => guard.retry(failed().id!, props.onLoadMedia)}
                    >{`${t("dialog.retry")} · ${failed().alt}`}</Button>
                  )}
                </Each>
              </NearTranscriptImages>
            );
          }}
        </Each>
      </View>
    </If>
  );
}
