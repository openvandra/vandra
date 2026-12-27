import type { Attachment as FileAttachment, Image as TranscriptImage } from "@vandra/app";
import {
  Attachment,
  AttachmentContent,
  AttachmentMedia,
  AttachmentTitle,
  AttachmentTrigger,
  Icon,
  IconButton,
  Text,
} from "agentui/native";
import { computed, Image, View } from "nsh";
import { sharedText, t } from "./messages.ts";
import { NearImages, NearTranscriptImages, previewGuard } from "./NearTranscriptImages.tsx";
import { OpenTranscriptImage } from "./OpenTranscriptImage.ts";
import type { ShownFile } from "./shownFiles.ts";
import {
  imageSource,
  requestImage,
  type TranscriptMediaState,
  transcriptImages,
} from "./transcriptMedia.ts";

export { TranscriptImages } from "./TranscriptImages.tsx";

/** The pictures sent with a message, as tiles at its end: a gallery's cards are
 * shares of its own width, which a message sent has none of. */
function SentImages(props: {
  images: readonly TranscriptImage[];
  pictures: readonly FileAttachment[];
  onDownloadFile?: (file: ShownFile) => void;
  media?: TranscriptMediaState;
  onLoadMedia?: (blob: string) => void;
}) {
  const open = OpenTranscriptImage();
  const automatic = !!NearImages().near;
  const items = () =>
    transcriptImages(props.images, props.media, props.onLoadMedia, t("media.image"), automatic).map(
      (image, index) => ({ ...image, title: props.pictures[index]?.name }),
    );
  return (
    <If when={props.images.length > 0}>
      <View class="w-full min-w-0 flex-row flex-wrap justify-end gap-2">
        <Each of={items()}>
          {(value, index) => {
            const guard = previewGuard(() => [value()]);
            const item = () => guard.items()[0];
            const name = () => props.pictures[index()]?.name || t("media.image");
            const waits = () => item().status === "deferred" && !!item().hasLoadRequest;
            const download = () => props.pictures[index()]?.image;
            return (
              <NearTranscriptImages guard={guard} blobs={item().id ? [item().id!] : []}>
                <View class="relative size-16 shrink-0">
                  <Attachment
                    variant="tile"
                    state={
                      item().status === "error"
                        ? "error"
                        : item().status === "pending"
                          ? "processing"
                          : item().status === "deferred"
                            ? "idle"
                            : "done"
                    }
                  >
                    <If
                      when={item().status === "done" && item().src}
                      else={
                        <AttachmentMedia>
                          <Icon name={item().status === "error" ? "ImageNotFound01" : "Image01"} />
                        </AttachmentMedia>
                      }
                    >
                      <AttachmentMedia variant="image">
                        {/* Only the native Image binding resolves an in-memory blob URL. */}
                        <Image
                          testID="attachment-image"
                          src={item().src ?? ""}
                          class="size-full object-cover"
                        />
                      </AttachmentMedia>
                    </If>
                    <AttachmentContent>
                      <AttachmentTitle>{name()}</AttachmentTitle>
                    </AttachmentContent>
                    <If
                      when={
                        waits() ||
                        (item().status === "done" && !item().src?.startsWith("blob:") && open)
                      }
                    >
                      <AttachmentTrigger
                        accessibilityLabel={waits() ? sharedText("image.load") : name()}
                        onPress={() =>
                          waits()
                            ? requestImage(items(), index(), props.onLoadMedia)
                            : open?.(item())
                        }
                      />
                    </If>
                  </Attachment>
                  <If when={item().status === "error" && item().hasLoadRequest}>
                    <View class="absolute bottom-0 left-0 rounded-full bg-background">
                      <IconButton
                        size="xs"
                        icon="Refresh"
                        label={t("dialog.retry")}
                        onPress={() => guard.retry(item().id!, props.onLoadMedia)}
                      />
                    </View>
                  </If>
                  <If
                    when={
                      download()?.blob &&
                      !download()?.blob.startsWith("local:") &&
                      props.onDownloadFile
                    }
                  >
                    <View class="absolute bottom-0 right-0 rounded-full bg-background">
                      <IconButton
                        size="xs"
                        icon="Download01"
                        label={`${t("file.download")} ${name()}`}
                        onPress={() => {
                          const image = download();
                          if (image?.blob)
                            props.onDownloadFile?.({
                              blob: image.blob,
                              name: name(),
                              mediaType: image.mediaType,
                              size: Number(image.size),
                            });
                        }}
                      />
                    </View>
                  </If>
                </View>
              </NearTranscriptImages>
            );
          }}
        </Each>
      </View>
    </If>
  );
}

export function TranscriptAttachments(props: {
  attachments: readonly FileAttachment[];
  images?: readonly TranscriptImage[];
  media?: TranscriptMediaState;
  onLoadMedia?: (blob: string) => void;
  onDownloadFile?: (file: ShownFile) => void;
}) {
  const pictures = computed(() => props.attachments.filter((file) => !!file.image));
  const images = computed(() => {
    // The Node names the same pictures by turn slot and by transcript slot.
    // Pair occurrences within this one message only. Keep extras and use an
    // already loaded transcript image if the original is not available.
    const recorded = props.images ?? [];
    const sent = pictures().map((file, index) => {
      const original = file.image!;
      const copy = recorded[index];
      if (!copy?.blob || imageSource(props.media, original.blob)?.src) return original;
      return !original.blob ||
        imageSource(props.media, copy.blob)?.src ||
        imageSource(props.media, original.blob)?.status === "error"
        ? copy
        : original;
    });
    return [...sent, ...recorded.slice(sent.length)];
  });
  return (
    <If when={props.attachments.length || props.images?.length}>
      <View class="w-full min-w-0 gap-2">
        <SentImages
          images={images()}
          pictures={pictures()}
          media={props.media}
          onLoadMedia={props.onLoadMedia}
          onDownloadFile={props.onDownloadFile}
        />
        <Each of={props.attachments.filter((file) => !file.image)}>
          {(file) => (
            <View class="self-end min-w-0 max-w-80 flex-row items-center gap-2 rounded-xl border border-border bg-card px-3 py-2">
              <Icon name="File01" size="sm" />
              <Text size="xs" class="min-w-0 shrink truncate">
                {file().name}
              </Text>
            </View>
          )}
        </Each>
      </View>
    </If>
  );
}
