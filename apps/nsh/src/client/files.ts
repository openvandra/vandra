import type { Remote } from "@openvandra/keywire/state";
import type { Attachment, Item } from "@vandra/app";
import { shownFilesForCall } from "../views/shownFiles.ts";
import { readWithin } from "./timeout.ts";
import { indexTranscript } from "./turns.ts";

export const MAX_FILE_BYTES = 8 * 1024 * 1024;
/** The largest file held in memory; a larger one is read as it is sent. */
export const HELD_FILE_BYTES = 8 * 1024 * 1024;
/** A file that is read from where it is as it is sent, never held whole. */
export interface StreamedFile {
  readonly name: string;
  readonly type: string;
  readonly size: number;
  preview?(): Promise<string>;
  open(offset: number): ReadableStream<Uint8Array>;
}
export type Attached = File | StreamedFile;
export interface FileLimits {
  files: number;
  each?: number;
  total?: number;
}
/** What the Node takes with one message. It says itself when a file is too large for it. */
export const MAX_FILES = 16;
/** The largest UTF-8 message body accepted by the Node. */
export const MAX_MESSAGE_BYTES = 64 * 1024;
export const OWN_FILES: FileLimits = { files: MAX_FILES };
/** What a guest of a shared conversation may send. */
export const GUEST_FILES: FileLimits = {
  files: 4,
  each: MAX_FILE_BYTES,
  total: 16 * 1024 * 1024,
};
const mib = (bytes: number) => bytes / 1024 / 1024;

/** One message's upload: how far it is, and a way to give it up. */
export class Upload {
  cancelled = false;
  readonly stopped: Promise<never>;
  #stop!: (cause: Error) => void;
  constructor(private progress: (name: string, share: number) => void = () => {}) {
    this.stopped = new Promise((_, reject) => {
      this.#stop = reject;
    });
    this.stopped.catch(() => {});
  }
  cancel(message = "Upload cancelled.") {
    this.cancelled = true;
    this.#stop(new Error(message));
  }
  sent(name: string, share: number) {
    if (!this.cancelled) this.progress(name, share);
  }
}

// sendFile uploads one file. A streamed one says how far it is, and fails with
// its own words, not with those of the connection that read it.
export async function sendFile(
  file: Attached,
  send: (file: Attached) => Promise<string>,
  upload: Upload,
): Promise<string> {
  if (upload.cancelled) return upload.stopped;
  // Keep a large transfer alive as long as it makes progress.
  let idle: ReturnType<typeof setTimeout> | undefined;
  const progress = () => {
    clearTimeout(idle);
    idle = setTimeout(
      () => upload.cancel("Attachment upload timed out. The message was not sent."),
      300_000,
    );
  };
  progress();
  try {
    if (!("open" in file)) return await Promise.race([send(file), upload.stopped]);
    return await streamFile(file, send, upload, progress);
  } finally {
    clearTimeout(idle);
  }
}

async function streamFile(
  file: StreamedFile,
  send: (file: Attached) => Promise<string>,
  upload: Upload,
  progress: () => void,
): Promise<string> {
  let failure: unknown;
  let opened = 0;
  const source: StreamedFile = {
    name: file.name,
    type: file.type,
    size: file.size,
    open(offset) {
      // It is read once to be hashed, then again to be sent.
      const sending = opened++ > 0;
      const reader = file.open(offset).getReader();
      let at = offset;
      upload.sent(file.name, sending ? at / file.size : 0);
      return new ReadableStream<Uint8Array>(
        {
          async pull(out) {
            if (upload.cancelled) throw new Error("Upload cancelled.");
            try {
              const { value, done } = await reader.read();
              if (done) return out.close();
              if (value.length && !upload.cancelled) progress();
              at += value.length;
              if (sending) upload.sent(file.name, at / file.size);
              out.enqueue(value);
            } catch (cause) {
              failure = cause;
              throw cause;
            }
          },
          cancel: (cause) => reader.cancel(cause),
        },
        { highWaterMark: 0 },
      );
    },
  };
  try {
    return await Promise.race([send(source), upload.stopped]);
  } catch (cause) {
    throw upload.cancelled ? cause : (failure ?? cause);
  }
}
export function fileName(name: string): string {
  if (
    !name ||
    new TextEncoder().encode(name).length > 255 ||
    /[/\\]/.test(name) ||
    Array.from(name).some((c) => c.charCodeAt(0) < 32 || c.charCodeAt(0) === 127) ||
    name === "." ||
    name === ".."
  )
    throw new Error("Choose a file with a name of at most 255 bytes and no directory.");
  return name;
}
export function validateFiles(
  files: readonly Pick<File, "name" | "size">[],
  limits: FileLimits = OWN_FILES,
) {
  if (files.length > limits.files) throw new Error(`Attach at most ${limits.files} files.`);
  let total = 0;
  for (const file of files) {
    fileName(file.name);
    if (!Number.isSafeInteger(file.size) || file.size < 0)
      throw new Error(`"${file.name}" has no known size. Choose it again.`);
    if (limits.each !== undefined && file.size > limits.each)
      throw new Error(
        `"${file.name}" is ${mib(file.size).toFixed(1)} MiB. Each attachment must be at most ${mib(limits.each)} MiB.`,
      );
    total += file.size;
  }
  if (limits.total !== undefined && total > limits.total)
    throw new Error(`Attachments must total at most ${mib(limits.total)} MiB.`);
}

export function validateMessage(text: string, files: readonly Attached[]) {
  validateFiles(files);
  if ((!text.trim() && !files.length) || new TextEncoder().encode(text).length > MAX_MESSAGE_BYTES)
    throw new Error("Write a message of at most 64 KiB.");
}

// One bounded read; cancelling or leaving the connection releases the stream.
export class FileDownload {
  #busy = false;
  #closed = false;
  #stop = new AbortController();
  #reader?: ReadableStreamDefaultReader<Uint8Array>;
  constructor(private remote: Pick<Remote, "readBlob">) {}
  async read(blob: string): Promise<Uint8Array> {
    if (this.#closed) throw new Error("Download connection closed.");
    if (this.#busy) throw new Error("Wait for the current download to finish.");
    this.#busy = true;
    try {
      const signal = this.#stop.signal;
      const result = await readWithin(
        () => this.remote.readBlob(blob, { maxSize: MAX_FILE_BYTES }),
        {
          signal,
          ms: 30_000,
          release: (late) => late.stream.cancel(),
        },
      );
      if (this.#closed) {
        void result.stream.cancel().catch(() => {});
        throw new Error("Download cancelled.");
      }
      const reader = result.stream.getReader();
      this.#reader = reader;
      if (!Number.isSafeInteger(result.size) || result.size < 0 || result.size > MAX_FILE_BYTES)
        throw new Error("Downloads are limited to 8 MiB.");
      const data = new Uint8Array(result.size);
      let length = 0;
      for (;;) {
        const { value, done } = await readWithin(() => reader.read(), { signal, ms: 30_000 });
        if (this.#closed) throw new Error("Download cancelled.");
        if (done) break;
        if (length + value.length > data.length)
          throw new Error("File exceeded its declared size.");
        data.set(value, length);
        length += value.length;
      }
      if (length !== data.length) throw new Error("File download was incomplete.");
      return data;
    } finally {
      void this.#reader?.cancel().catch(() => {});
      this.#reader = undefined;
      this.#busy = false;
    }
  }
  close() {
    this.#closed = true;
    this.#stop.abort();
    void this.#reader?.cancel().catch(() => {});
  }
}

export function downloadName(
  items: readonly Item[],
  attachments: readonly Attachment[],
  blob: string,
): string {
  let name = attachments.find((file) => file.image?.blob === blob)?.name;
  if (!name) {
    const index = indexTranscript(items, []);
    for (const item of items) {
      if (item.kind.case !== "toolCall") continue;
      const result = index.results.get(item.kind.value.callId);
      const shown = shownFilesForCall(item.kind.value, result?.output ?? "");
      name = [...shown.files, ...shown.media].find((file) => file.blob === blob)?.name;
      if (name) break;
    }
  }
  if (!name) throw new Error("This file is not in the open conversation.");
  return fileName(name);
}
