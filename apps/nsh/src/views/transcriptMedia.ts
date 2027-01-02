import type { Attachment as FileAttachment, Image } from "@vandra/app";
import type { MediaItem } from "agentui/native";
import { automaticPreview, type ImageErrorCode, type ImageState } from "../client/media.ts";
import { t } from "./messages.ts";
import type { ShownFile, ShownMedia } from "./shownFiles.ts";

export type ImageSource = Pick<MediaItem, "src" | "status"> & { error?: ImageErrorCode };
export type TranscriptMediaState =
  Readonly<Record<string, ImageSource>> | ((blob: string) => ImageSource | undefined);
export function formatMediaBytes(bytes: number | bigint): string {
  const n = Number(bytes);
  if (!Number.isFinite(n) || n <= 0) return "0 B";
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(n < 10 * 1024 ? 1 : 0)} KB`;
  return `${(n / (1024 * 1024)).toFixed(1)} MB`;
}

export function imageErrorText(error?: ImageErrorCode | string): string | undefined {
  switch (error) {
    case "timeout":
      return t("image.error.timeout");
    case "too-large":
      return t("image.error.tooLarge");
    case "unsupported":
      return t("image.error.unsupported");
    case "incomplete":
      return t("image.error.incomplete");
    case "failed":
      return t("image.error.failed");
    default:
      return undefined;
  }
}

export function imageSource(media: TranscriptMediaState | undefined, blob: string) {
  return typeof media === "function" ? media(blob) : media?.[blob];
}

export function previewSource(
  state: ImageState | undefined,
  local?: ImageSource,
): ImageSource | undefined {
  if (state?.src) return { src: state.src, status: "done" };
  if (local) return local;
  if (state?.status === "unavailable") return { status: "error", error: state.error };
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
  online = true,
): (MediaItem & { managed: boolean; error?: ImageErrorCode })[] {
  return images.map((image, index) => {
    const state = image.blob ? imageSource(media, image.blob) : undefined;
    const local = image.blob.startsWith("local:");
    const hasLoadRequest = !!image.blob && !!onLoad && !local;
    const waiting = local || (online && automatic && hasLoadRequest && automaticPreview(image));
    const status =
      state?.status ?? (state?.src ? "done" : hasLoadRequest || local ? "deferred" : "error");
    const effectiveStatus = status === "deferred" && waiting ? ("pending" as const) : status;
    const size = Number(image.size ?? 0);
    const reason = effectiveStatus === "error" ? imageErrorText(state?.error) : undefined;
    const source = {
      ...state,
      id: image.blob || `unavailable-${index}`,
      width: image.width || undefined,
      height: image.height || undefined,
      status: effectiveStatus,
      ...(effectiveStatus === "deferred" && size > 0 ? { fileSize: formatMediaBytes(size) } : {}),
      ...(reason ? { description: reason } : {}),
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

export function sentImageDownloadTarget(options: {
  picture?: FileAttachment;
  image: Image;
  fallbackName: string;
  canDownloadFile?: (file: ShownFile) => boolean;
}): ShownFile | undefined {
  const original = options.picture?.image;
  const fromOriginal = Boolean(original?.blob);
  const source = fromOriginal ? original : options.image;
  if (!source?.blob || source.blob.startsWith("local:")) return undefined;
  const file: ShownFile = {
    blob: source.blob,
    name: options.picture?.name || options.fallbackName,
    mediaType: source.mediaType,
    size: Number(source.size),
  };
  if (fromOriginal) {
    if (options.canDownloadFile && !options.canDownloadFile(file)) return undefined;
    return file;
  }
  return options.canDownloadFile?.(file) ? file : undefined;
}
