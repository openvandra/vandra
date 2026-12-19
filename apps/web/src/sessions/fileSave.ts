import { appSaveFile } from "../shared/shell.ts";
import { androidFileSave } from "./androidFileSave.ts";
import type { FileSink } from "./fileDownload.ts";

// The File System Access API's picker, where the browser has it: Chromium
// on a desktop, and the Windows app's WebView2.
interface SavePicker {
  showSaveFilePicker(opts: { suggestedName: string }): Promise<{
    createWritable(): Promise<{
      write(chunk: Uint8Array): Promise<void>;
      close(): Promise<void>;
      abort(): Promise<void>;
    }>;
  }>;
}

// heldFor is how long a file handed over whole stays readable, for the
// browser or the app to save it from.
const heldFor = 10 * 60_000;

// maxHeldFileBytes bounds the bytes buffered in memory when the browser
// has no File System Access save picker.
export const maxHeldFileBytes = 128 << 20;

// saveFile is where a file called name is saved: a file the reader picks,
// written as it comes, where the browser can; else the file held in the
// page until whole, then handed to the browser, or the app, to save or
// share. Undefined if the reader closed the picker.
export async function saveFile(
  name: string,
  opts?: { maxBytes?: number },
): Promise<FileSink | undefined> {
  if (window.vandraShell) return androidFileSave(name);
  const maxBytes = opts?.maxBytes ?? maxHeldFileBytes;
  const picker = globalThis as unknown as Partial<SavePicker>;
  if (typeof picker.showSaveFilePicker === "function" && window.top === window) {
    let handle: Awaited<ReturnType<SavePicker["showSaveFilePicker"]>>;
    try {
      handle = await picker.showSaveFilePicker({ suggestedName: name });
    } catch (e) {
      if (e instanceof DOMException && e.name === "AbortError") return undefined;
      return heldFile(name, maxBytes);
    }
    const w = await handle.createWritable();
    return { write: (c) => w.write(c), close: () => w.close(), abort: () => w.abort() };
  }
  return heldFile(name, maxBytes);
}

// heldFile keeps a file's bytes until whole, bounded by maxBytes, then hands
// them over as a download: a browser saves it, the iOS app offers it to share
// or open. Its type says nothing the page might show, only bytes to save.
function heldFile(name: string, maxBytes = maxHeldFileBytes): FileSink {
  let parts: Uint8Array[] = [];
  let total = 0;
  return {
    write: async (c) => {
      total += c.byteLength;
      if (total > maxBytes) {
        parts = [];
        throw new Error("file is too large to save in memory");
      }
      parts.push(c);
    },
    close: async () => {
      const url = URL.createObjectURL(
        new Blob(parts as BlobPart[], { type: "application/octet-stream" }),
      );
      parts = [];
      total = 0;
      const save = appSaveFile();
      if (save) {
        try {
          await save(url, name);
        } finally {
          URL.revokeObjectURL(url);
        }
        return;
      }
      const a = document.createElement("a");
      a.href = url;
      a.download = name;
      a.rel = "noopener";
      document.body.append(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), heldFor);
    },
    abort: async () => {
      parts = [];
      total = 0;
    },
  };
}
