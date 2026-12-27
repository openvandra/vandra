import type { Image } from "@vandra/app";
import type { MediaItem } from "agentui/native";
import { automaticPreview, type ImageState } from "../client/media.ts";
import type { ShownMedia } from "./shownFiles.ts";

export type ImageSource = Pick<MediaItem, "src" | "status">;
export type TranscriptMediaState =
  | Readonly<Record<string, ImageSource>>
  | ((blob: string) => ImageSource | undefined);

export function imageSource(media: TranscriptMediaState | undefined, blob: string) {
  return typeof media === "function" ? media(blob) : media?.[blob];
}

export function previewSource(
  state: ImageState | undefined,
  local?: ImageSource,
): ImageSource | undefined {
  if (state?.src) return { src: state.src, status: "done" };
  if (local) return local;
  if (state?.status === "unavailable") return { status: "error" };
  if (state?.status === "loading" || state?.status === "queued") return { status: "pending" };
  return undefined;
}

export function requestImage(items: MediaItem[], index: number, load?: (blob: string) => void) {
  const item = items[index];
  if (item?.hasLoadRequest && item.id) load?.(item.id);
}

export function transcriptImages(
  images: readonly (Image | ShownMedia)[],
  media: TranscriptMediaState | undefined,
  onLoad: ((blob: string) => void) | undefined,
  label: string,
  automatic = false,
): (MediaItem & { managed: boolean })[] {
  return images.map((image, index) => {
    const state = image.blob ? imageSource(media, image.blob) : undefined;
    const local = image.blob.startsWith("local:");
    const hasLoadRequest = !!image.blob && !!onLoad && !local;
    const waiting = local || (automatic && hasLoadRequest && automaticPreview(image));
    const status =
      state?.status ?? (state?.src ? "done" : hasLoadRequest || local ? "deferred" : "error");
    const source = {
      ...state,
      id: image.blob || `unavailable-${index}`,
      width: image.width || undefined,
      height: image.height || undefined,
      status: status === "deferred" && waiting ? ("pending" as const) : status,
      // A deferred item also looks pending while its row waits for a
      // viewport notification. Only the scheduler owns a real pending read.
      managed: state?.status === "pending",
      hasLoadRequest,
    };
    if ("name" in image && image.mediaType.startsWith("video/"))
      return { ...source, kind: "video", title: image.name || "Video" };
    return { ...source, kind: "image", alt: ("name" in image && image.name) || label };
  });
}
