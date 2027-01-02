import { signal } from "nsh";
import { CancelledError } from "./client/timeout.ts";
import { saveFile } from "./save-file.ts";

export type AttachmentDownloadState =
  | { status: "idle" }
  | { status: "downloading" }
  | { status: "saving" }
  | { status: "error"; message: string };

export type AttachmentDownloadResult =
  | { status: "saved" }
  | { status: "cancelled" }
  | { status: "busy" }
  | { status: "stale" }
  | { status: "error"; message: string };

export type SaveDownloadedFile = (
  file: { name: string; data: Uint8Array },
  current: () => boolean,
) => ReturnType<typeof saveFile>;

export interface AttachmentDownloadRequest {
  scope: string;
  blob: string;
  isCurrent: () => boolean;
  read: (signal: AbortSignal) => Promise<{ name: string; data: Uint8Array }>;
  save?: SaveDownloadedFile;
}

const IDLE: AttachmentDownloadState = { status: "idle" };
const DOWNLOADING: AttachmentDownloadState = { status: "downloading" };
const SAVING: AttachmentDownloadState = { status: "saving" };

function errorMessage(cause: unknown): string {
  if (cause instanceof Error && cause.message) return cause.message;
  const text = String(cause).trim();
  return text.startsWith("Error: ") ? text.slice("Error: ".length) : text;
}

function isCancellation(cause: unknown): boolean {
  return cause instanceof CancelledError || (cause instanceof Error && cause.name === "AbortError");
}

interface ActiveDownload {
  scope: string;
  blob: string;
  phase: "downloading" | "saving";
  abort: AbortController;
}

/**
 * Coordinates attachment downloads and OS save/share dialogs single-flight
 * across sessions and guest views so concurrent clicks never race into
 * native save-panel lock errors or leak stale errors across session switches.
 */
export function createAttachmentDownloads(defaultSave: SaveDownloadedFile = saveFile) {
  const version = signal(0);
  const bump = () => version.set(version() + 1);
  let active: ActiveDownload | undefined;
  let failure: { scope: string; blob: string; message: string } | undefined;

  const clearBlobError = (scope: string, blob?: string) => {
    if (failure?.scope !== scope || (blob !== undefined && failure.blob !== blob)) return false;
    failure = undefined;
    return true;
  };

  return {
    state(scope: string, blob: string): AttachmentDownloadState {
      version();
      if (active && active.scope === scope && active.blob === blob) {
        return active.phase === "saving" ? SAVING : DOWNLOADING;
      }
      const message = failure?.scope === scope && failure.blob === blob ? failure.message : "";
      return message ? { status: "error", message } : IDLE;
    },

    busy(): boolean {
      version();
      return active !== undefined;
    },

    clearError(scope: string, blob: string) {
      if (clearBlobError(scope, blob)) bump();
    },

    clearScope(scope: string) {
      const hadError = clearBlobError(scope);
      // Cancel an in-flight network read when leaving its session/guest view.
      // Once the OS save dialog is open, keep the global lock until it closes.
      if (active && active.scope === scope && active.phase === "downloading") {
        active.abort.abort();
      }
      if (hadError) bump();
    },

    async start(request: AttachmentDownloadRequest): Promise<AttachmentDownloadResult> {
      if (active) return { status: "busy" };
      if (!request.isCurrent()) return { status: "stale" };

      const abort = new AbortController();
      const entry: ActiveDownload = {
        scope: request.scope,
        blob: request.blob,
        phase: "downloading",
        abort,
      };
      active = entry;
      clearBlobError(request.scope, request.blob);
      bump();

      const save = request.save ?? defaultSave;
      const stillCurrent = () => !abort.signal.aborted && request.isCurrent();

      try {
        const downloaded = await request.read(abort.signal);
        if (!stillCurrent()) return { status: "stale" };

        entry.phase = "saving";
        bump();

        const saved = await save(downloaded, stillCurrent);
        if (saved === false) {
          if (request.isCurrent()) {
            clearBlobError(request.scope, request.blob);
            bump();
          }
          return { status: "cancelled" };
        }
        if (saved === undefined || !stillCurrent()) return { status: "stale" };
        clearBlobError(request.scope, request.blob);
        bump();
        return { status: "saved" };
      } catch (cause) {
        if (!request.isCurrent()) return { status: "stale" };
        if (abort.signal.aborted || isCancellation(cause)) return { status: "cancelled" };
        const message = errorMessage(cause);
        failure = { scope: request.scope, blob: request.blob, message };
        bump();
        return { status: "error", message };
      } finally {
        if (active === entry) {
          active = undefined;
          bump();
        }
      }
    },
  };
}

export const attachmentDownloads = createAttachmentDownloads();
