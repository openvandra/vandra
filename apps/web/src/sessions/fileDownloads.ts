import { Failure } from "@openvandra/keywire/state";
import { type BlobReads, download, type FileSink } from "./fileDownload.ts";
import { type PrepareClient, prepare } from "./filePrepare.ts";
import type { ShownFile } from "./shownFiles.ts";

// DownloadState is where a file's download stands: preparing, the bytes
// the Node has hashed of a file it keeps by reference; read, the bytes
// written so far; failed, till asked again, gone if the file shown
// changed or is no longer there.
export type DownloadState =
  | { state: "idle" }
  | { state: "preparing"; hashed: number }
  | { state: "reading"; read: number }
  | { state: "failed"; gone: boolean };

// maxDownloads bounds the downloads at once.
const maxDownloads = 4;

// The states that are not progress are each one value, so a view that
// asks again sees nothing new.
const idle: DownloadState = { state: "idle" };
const failed: DownloadState = { state: "failed", gone: false };
const gone: DownloadState = { state: "failed", gone: true };

// FileDownloads runs the downloads of a Node's files, apart from what
// shows them, so a download goes on while its file is scrolled away.
export class FileDownloads {
  readonly #client: BlobReads & PrepareClient;
  readonly #running = new Map<string, { state: DownloadState; stop: AbortController }>();
  readonly #failed = new Map<string, DownloadState>();
  readonly #watchers = new Map<string, Set<() => void>>();

  constructor(client: BlobReads & PrepareClient) {
    this.#client = client;
  }

  state(blob: string): DownloadState {
    return this.#running.get(blob)?.state ?? this.#failed.get(blob) ?? idle;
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
  async start(
    file: ShownFile,
    destination: FileSink | Promise<FileSink | undefined>,
  ): Promise<void> {
    if (this.#running.has(file.blob) || this.full()) {
      await (await destination)?.abort();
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
      const sink = await destination;
      if (!sink) return;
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
        () => {
          run.state = { state: "preparing", hashed: 0 };
          this.#tell(file.blob);
          return prepare(
            this.#client,
            file.blob,
            (hashed) => {
              run.state = { state: "preparing", hashed };
              this.#tell(file.blob);
            },
            run.stop.signal,
          );
        },
      );
    } catch (e) {
      if (!run.stop.signal.aborted)
        this.#failed.set(file.blob, e instanceof Failure && e.code === "gone" ? gone : failed);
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
