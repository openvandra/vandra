import { type BlobReads, download, type FileSink } from "./fileDownload.ts";
import type { ShownFile } from "./shownFiles.ts";

// DownloadState is where a file's download stands: read, the bytes
// written so far; failed, till asked again.
export type DownloadState =
  | { state: "idle" }
  | { state: "reading"; read: number }
  | { state: "failed" };

// maxDownloads bounds the downloads at once.
const maxDownloads = 4;

const idle: DownloadState = { state: "idle" };

// FileDownloads runs the downloads of a Node's files, apart from what
// shows them, so a download goes on while its file is scrolled away.
export class FileDownloads {
  readonly #client: BlobReads;
  readonly #running = new Map<string, { state: DownloadState; stop: AbortController }>();
  readonly #failed = new Set<string>();
  readonly #watchers = new Map<string, Set<() => void>>();

  constructor(client: BlobReads) {
    this.#client = client;
  }

  state(blob: string): DownloadState {
    return this.#running.get(blob)?.state ?? (this.#failed.has(blob) ? { state: "failed" } : idle);
  }

  // full says no other download may start till one ends.
  full(): boolean {
    return this.#running.size >= maxDownloads;
  }

  watch(blob: string, f: () => void): () => void {
    const set = this.#watchers.get(blob) ?? new Set();
    this.#watchers.set(blob, set);
    set.add(f);
    return () => {
      set.delete(f);
      if (set.size === 0) this.#watchers.delete(blob);
    };
  }

  // start downloads file into sink, unless it is downloading already or
  // too many are; it resolves once the download ends.
  async start(file: ShownFile, sink: FileSink): Promise<void> {
    if (this.#running.has(file.blob) || this.full()) {
      await sink.abort();
      return;
    }
    const run = {
      state: { state: "reading", read: 0 } as DownloadState,
      stop: new AbortController(),
    };
    this.#running.set(file.blob, run);
    this.#failed.delete(file.blob);
    this.#tell(file.blob);
    try {
      await download(
        this.#client,
        file.blob,
        file.size,
        sink,
        (read) => {
          run.state = { state: "reading", read };
          this.#tell(file.blob);
        },
        run.stop.signal,
      );
    } catch {
      if (!run.stop.signal.aborted) this.#failed.add(file.blob);
    } finally {
      this.#running.delete(file.blob);
      this.#tell(file.blob);
    }
  }

  cancel(blob: string): void {
    this.#running.get(blob)?.stop.abort();
  }

  #tell(blob: string) {
    for (const f of this.#watchers.get(blob) ?? []) f();
  }
}
