import { context } from "nsh";
import type { AttachmentDownloadState } from "../attachment-downloads.ts";
import type { ShownFile } from "./shownFiles.ts";

export interface AttachmentPreviewRequest {
  file: ShownFile;
  scope: string;
  read: (maxSize: number, signal: AbortSignal) => Promise<Uint8Array>;
  onDownload?: () => void;
  downloadState?: () => AttachmentDownloadState;
  downloadBusy?: () => boolean;
  clearDownloadError?: () => void;
}

export const OpenAttachmentPreview = context<
  ((request: AttachmentPreviewRequest | undefined, scope?: string) => void) | undefined
>(undefined);
