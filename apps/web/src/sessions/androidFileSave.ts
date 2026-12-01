import { shellReplies } from "../shared/shell.ts";
import type { FileSink } from "./fileDownload.ts";

// Android's DownloadManager cannot read a page's blob URLs. Send bounded,
// acknowledged chunks to the shell, which publishes the completed file in Downloads.
export async function androidFileSave(name: string): Promise<FileSink | undefined> {
  const shell = window.vandraShell;
  const listen = shellReplies();
  if (!shell || !listen) return undefined;
  const id = crypto.randomUUID();
  const ask = (op: string, data = "") =>
    new Promise<void>((resolve, reject) => {
      const stop = listen((json) => {
        let body: { kind?: string; id?: string; error?: string };
        try {
          body = JSON.parse(json);
        } catch {
          return;
        }
        if (body.kind !== "file" || body.id !== id) return;
        clearTimeout(timer);
        stop();
        if (body.error) reject(new Error(body.error));
        else resolve();
      });
      const timer = setTimeout(() => {
        stop();
        // A late native write must not leave an unpublished file behind.
        try {
          shell.postMessage(JSON.stringify({ kind: "file", id, op: "abort", data: "" }));
        } catch {
          // The page may already have lost its bridge.
        }
        reject(new Error("file save timed out"));
      }, 30_000);
      try {
        shell.postMessage(JSON.stringify({ kind: "file", id, op, data }));
      } catch (error) {
        clearTimeout(timer);
        stop();
        reject(error);
      }
    });
  await ask("start", name);
  return {
    write: async (chunk) => {
      for (let at = 0; at < chunk.length; at += 48 * 1024) {
        const bytes = chunk.subarray(at, at + 48 * 1024);
        let binary = "";
        for (const byte of bytes) binary += String.fromCharCode(byte);
        await ask("write", btoa(binary));
      }
    },
    close: () => ask("close"),
    abort: () => ask("abort"),
  };
}
