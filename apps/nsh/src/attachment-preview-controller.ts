import { signal } from "nsh";
import {
  type AttachmentPreviewContent,
  classifyAttachmentPreview,
  decodeAttachmentPreview,
  MAX_ATTACHMENT_PREVIEW_BYTES,
} from "./views/attachmentPreview.ts";
import type { AttachmentPreviewRequest } from "./views/OpenAttachmentPreview.ts";

export type AttachmentPreviewState =
  | { status: "closed" }
  | { status: "loading"; request: AttachmentPreviewRequest }
  | { status: "ready"; request: AttachmentPreviewRequest; content: AttachmentPreviewContent }
  | {
      status: "unsupported";
      request: AttachmentPreviewRequest;
      reason: "type" | "too-large" | "binary";
    }
  | { status: "error"; request: AttachmentPreviewRequest; message: string };

const CLOSED: AttachmentPreviewState = { status: "closed" };

function errorMessage(cause: unknown): string {
  if (cause instanceof Error && cause.message) return cause.message;
  const text = String(cause).trim();
  return text.startsWith("Error: ") ? text.slice("Error: ".length) : text;
}

/**
 * Manages the lifecycle of the active read-only attachment preview: enforces
 * size/type bounds before reading, aborts superseded reads, and drops state
 * immediately on close or access loss.
 */
export function createAttachmentPreviewController() {
  const state = signal<AttachmentPreviewState>(CLOSED);
  let token = 0;
  let activeAbort: AbortController | undefined;

  const cancelInFlight = () => {
    activeAbort?.abort();
    activeAbort = undefined;
  };

  const open = (request: AttachmentPreviewRequest | undefined) => {
    cancelInFlight();
    const myToken = ++token;
    if (!request) {
      state.set(CLOSED);
      return;
    }
    if (request.file.size > MAX_ATTACHMENT_PREVIEW_BYTES) {
      state.set({ status: "unsupported", request, reason: "too-large" });
      return;
    }
    if (classifyAttachmentPreview(request.file) === "unsupported") {
      state.set({ status: "unsupported", request, reason: "type" });
      return;
    }

    const abort = new AbortController();
    activeAbort = abort;
    state.set({ status: "loading", request });

    void request
      .read(MAX_ATTACHMENT_PREVIEW_BYTES, abort.signal)
      .then((bytes) => {
        if (myToken !== token || abort.signal.aborted) return;
        activeAbort = undefined;
        const decoded = decodeAttachmentPreview(request.file, bytes);
        if (!decoded.ok) {
          state.set({ status: "unsupported", request, reason: decoded.reason });
          return;
        }
        state.set({ status: "ready", request, content: decoded.content });
      })
      .catch((cause) => {
        if (myToken !== token || abort.signal.aborted) return;
        activeAbort = undefined;
        state.set({ status: "error", request, message: errorMessage(cause) });
      });
  };

  const retry = () => {
    const current = state();
    if (current.status === "error") open(current.request);
  };

  const close = () => {
    open(undefined);
  };

  return {
    state,
    open,
    retry,
    close,
    currentRequest(): AttachmentPreviewRequest | undefined {
      const current = state();
      return current.status === "closed" ? undefined : current.request;
    },
  };
}

export type AttachmentPreviewController = ReturnType<typeof createAttachmentPreviewController>;
