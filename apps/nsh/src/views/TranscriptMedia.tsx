import type { Attachment as FileAttachment, Image as TranscriptImage } from "@vandra/app";
import {
  Attachment,
  AttachmentContent,
  AttachmentMedia,
  AttachmentTitle,
  AttachmentTrigger,
  Button,
  Icon,
  IconButton,
  Text,
} from "agentui/native";
import { computed, Image, View } from "nsh";
import type { AttachmentDownloadState } from "../attachment-downloads.ts";
import { sharedText, t } from "./messages.ts";
import { NearImages, NearTranscriptImages, previewGuard } from "./NearTranscriptImages.tsx";
import { OpenTranscriptImage } from "./OpenTranscriptImage.ts";
import type { ShownFile } from "./shownFiles.ts";
import {
  imageSource,
  requestImage,
  sentImageDownloadTarget,
  type TranscriptMediaState,
  transcriptImages,
} from "./transcriptMedia.ts";

export { TranscriptImages } from "./TranscriptImages.tsx";

/** The pictures sent with a message, as tiles at its end: a gallery's cards are
 * shares of its own width, which a message sent has none of. */
function SentImages(props: {
  images: readonly TranscriptImage[];
  pictures: readonly FileAttachment[];
  scope?: string;
  onDownloadFile?: (file: ShownFile) => void;
  canDownloadFile?: (file: ShownFile) => boolean;
  downloadState?: (blob: string) => AttachmentDownloadState;
  downloadBusy?: () => boolean;
  onClearDownloadError?: (blob: string) => void;
  media?: TranscriptMediaState;
  onLoadMedia?: (blob: string) => void;
}) {
  const open = OpenTranscriptImage();
  const nearContext = NearImages();
  const automatic = !!nearContext.near;
  const online = () => nearContext.connected?.() !== false;
  return (
    <If when={props.images.length > 0}>
      <View class="w-full min-w-0 flex-row flex-wrap justify-end gap-2">
        {/* Key by blob so updating one tile's load state never remounts sibling watchers. */}
        <Each of={props.images} key={(image, index) => image.blob || `sent-${index}`}>
          {(image, index) => {
            const name = () => props.pictures[index()]?.name || t("media.image");
            const guard = previewGuard(() =>
              transcriptImages(
                [image()],
                props.media,
                props.onLoadMedia,
                t("media.image"),
                automatic,
                online(),
              ).map((entry) => ({ ...entry, title: props.pictures[index()]?.name })),
            );
            const item = () => guard.items()[0];
            const waits = () => item().status === "deferred" && !!item().hasLoadRequest;
            const retryable = () => item().status === "error" && !!item().hasLoadRequest;
            const downloadTarget = () =>
              sentImageDownloadTarget({
                picture: props.pictures[index()],
                image: image(),
                fallbackName: t("media.image"),
                canDownloadFile: props.canDownloadFile,
              });
            const downloadBlob = () => downloadTarget()?.blob;
            const dlState = () => {
              const blob = downloadBlob();
              return blob && props.downloadState
                ? props.downloadState(blob)
                : { status: "idle" as const };
            };
            const dlError = () => {
              const state = dlState();
              return state.status === "error" ? state.message : "";
            };
            const triggerDownload = () => {
              const target = downloadTarget();
              if (target) props.onDownloadFile?.(target);
            };
            const downloadable = () => Boolean(downloadTarget() && props.onDownloadFile);
            return (
              <NearTranscriptImages guard={guard} blobs={item().id ? [item().id!] : []}>
                <View class="items-end gap-1">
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
                            <Icon
                              name={item().status === "error" ? "ImageNotFound01" : "Image01"}
                            />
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
                          retryable() ||
                          (item().status === "done" && !item().src?.startsWith("blob:") && open)
                        }
                      >
                        <AttachmentTrigger
                          class={waits() || retryable() ? undefined : "cursor-zoom-in"}
                          accessibilityLabel={
                            waits()
                              ? sharedText("image.load")
                              : retryable()
                                ? `${t("dialog.retry")} · ${String(item().description || name())}`
                                : name()
                          }
                          onPress={() =>
                            waits()
                              ? requestImage(guard.items(), 0, props.onLoadMedia)
                              : retryable()
                                ? guard.retry(item().id!, props.onLoadMedia)
                                : open?.(item(), {
                                    scope: props.scope,
                                    download: downloadable()
                                      ? {
                                          run: triggerDownload,
                                          state: props.downloadState ? dlState : undefined,
                                          busy: props.downloadBusy,
                                          clearError: props.onClearDownloadError
                                            ? () => {
                                                const blob = downloadBlob();
                                                if (blob) props.onClearDownloadError?.(blob);
                                              }
                                            : undefined,
                                        }
                                      : undefined,
                                  })
                          }
                        />
                      </If>
                    </Attachment>
                    <If when={retryable()}>
                      <View class="absolute bottom-0 left-0 rounded-full bg-background">
                        <IconButton
                          size="xs"
                          icon="Refresh"
                          label={t("dialog.retry")}
                          onPress={() => guard.retry(item().id!, props.onLoadMedia)}
                        />
                      </View>
                    </If>
                    <If when={downloadable()}>
                      <View class="absolute bottom-0 right-0 rounded-full bg-background">
                        <IconButton
                          size="xs"
                          icon="Download01"
                          label={`${t("file.download")} ${name()}`}
                          disabled={Boolean(props.downloadBusy?.())}
                          onPress={triggerDownload}
                        />
                      </View>
                    </If>
                  </View>
                  <If when={item().status === "error"}>
                    <Text size="xs" tone="destructive" class="max-w-44 text-right">
                      {String(item().description || sharedText("image.failed"))}
                    </Text>
                  </If>
                  <If when={dlError()}>
                    <View class="max-w-44 items-end gap-1">
                      <Text size="xs" tone="destructive" class="text-right">
                        {dlError()}
                      </Text>
                      <View class="flex-row flex-wrap justify-end gap-1">
                        <If when={downloadable()}>
                          <Button
                            size="sm"
                            variant="outline"
                            disabled={Boolean(props.downloadBusy?.())}
                            onPress={triggerDownload}
                          >
                            {t("dialog.retry")}
                          </Button>
                        </If>
                        <If when={props.onClearDownloadError && downloadBlob()}>
                          <Button
                            size="sm"
                            variant="ghost"
                            onPress={() => {
                              const blob = downloadBlob();
                              if (blob) props.onClearDownloadError?.(blob);
                            }}
                          >
                            {sharedText("voice.dismiss")}
                          </Button>
                        </If>
                      </View>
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
  scope?: string;
  onLoadMedia?: (blob: string) => void;
  onDownloadFile?: (file: ShownFile) => void;
  canDownloadFile?: (file: ShownFile) => boolean;
  downloadState?: (blob: string) => AttachmentDownloadState;
  downloadBusy?: () => boolean;
  onClearDownloadError?: (blob: string) => void;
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
          scope={props.scope}
          onLoadMedia={props.onLoadMedia}
          onDownloadFile={props.onDownloadFile}
          canDownloadFile={props.canDownloadFile}
          downloadState={props.downloadState}
          downloadBusy={props.downloadBusy}
          onClearDownloadError={props.onClearDownloadError}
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
