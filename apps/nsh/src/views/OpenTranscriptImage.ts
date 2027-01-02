import type { MediaItem } from "agentui/native";
import { context } from "nsh";
import type { AttachmentDownloadState } from "../attachment-downloads.ts";

export interface TranscriptImageDownload {
  run: () => void;
  state?: () => AttachmentDownloadState;
  busy?: () => boolean;
  clearError?: () => void;
}

export interface OpenTranscriptImageOptions {
  scope?: string;
  download?: TranscriptImageDownload;
}

export type OpenTranscriptImageFn = (
  image: MediaItem | undefined,
  options?: OpenTranscriptImageOptions,
) => void;

export interface TranscriptImageOpenGuard {
  scope: string;
  isActive: () => boolean;
  canOpenBlob: (blob: string) => boolean;
}

export function guardTranscriptImageOpen(
  forward: OpenTranscriptImageFn | undefined,
  guard: TranscriptImageOpenGuard,
): OpenTranscriptImageFn | undefined {
  if (!forward) return undefined;
  return (image, options) => {
    if (options?.scope !== undefined && options.scope !== guard.scope) return;
    if (!image) {
      forward(undefined, { scope: guard.scope });
      return;
    }
    if (!guard.isActive()) return;
    if (image.id && !image.id.startsWith("local:") && !guard.canOpenBlob(image.id)) return;
    forward(image, { ...options, scope: guard.scope });
  };
}

export const OpenTranscriptImage = context<OpenTranscriptImageFn | undefined>(undefined);
