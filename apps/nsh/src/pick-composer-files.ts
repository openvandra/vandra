import type { ComposerDrop, ComposerPaste } from "agentui/native";
// biome-ignore lint/style/useNodejsImportProtocol: NSH exposes this module without the Node prefix.
import { lstat } from "fs/promises";
import { Picker, platform } from "nsh";
import {
  type Attached,
  type FileLimits,
  fileName,
  MAX_MESSAGE_BYTES,
  OWN_FILES,
  validateFiles,
} from "./client/files.ts";
import { diskFile, filePanel } from "./disk-file.ts";

export type NativeFiles = { files: ComposerDrop["files"]; uris?: string[]; mimeTypes?: string[] };
export type FileInput = boolean | NativeFiles;

// A phone's picker gives a file whole, so there it has to fit in memory.
const PICKED_FILE_BYTES = 64 * 1024 * 1024;

function webAddress(uri: string) {
  return /^https?:\/\//i.test(uri) && URL.canParse(uri);
}

// The native editor already pastes text accompanying inline bytes. Only a
// list of web addresses needs a text insertion in place of the file event.
export function droppedText({ files, uris = [] }: NativeFiles) {
  return !files.length && uris.every(webAddress) ? uris.join("\n") : "";
}

export function planPaste(body: string, paste: ComposerPaste) {
  const { files, uris } = paste;
  // File managers also put file names on the clipboard. Only inline bytes
  // can carry accompanying text. Web addresses are inserted exactly once.
  if (!files.length && uris.length && !droppedText(paste)) return { text: "", attachments: paste };
  const text = files.length || !uris.length ? paste.text : droppedText(paste);
  const encoder = new TextEncoder();
  const data = encoder.encode(text);
  if (text && data.length + encoder.encode(body).length > MAX_MESSAGE_BYTES) {
    const attachment = { name: "Pasted text.txt", mime: "text/plain", data };
    return {
      text: "",
      attachments: { files: [attachment, ...files], uris: files.length ? uris : [] },
    };
  }
  return { text, attachments: files.length ? paste : undefined };
}

async function localFile(uri: string, type: string) {
  // Accept an absolute path with no authority or an explicit localhost.
  // Check before URL normalizes backslashes, drive-like hosts and controls.
  if (!/^file:(?:\/\/(?:localhost)?)?\/(?!\/)/i.test(uri))
    throw new Error("Choose a file on this device with the + button.");
  let path: string;
  try {
    const url = new URL(uri);
    if (url.host || /[?#\\\r\n\t]|%2f|%5c/i.test(uri) || uri.trim() !== uri) throw new Error();
    path = decodeURIComponent(url.pathname).replace(/\/$/, "");
    if (!path.startsWith("/") || path.startsWith("//") || path.includes("\0")) throw new Error();
  } catch {
    throw new Error("Invalid file address. Choose the file with the + button.");
  }
  // The engine lets the app see only what the user pasted or dropped: ask it
  // before the file is read by its path.
  await lstat(path).catch(() => {
    const name = fileName(path.slice(path.lastIndexOf("/") + 1));
    throw new Error(`Cannot read "${name}". It may have moved, or Vandra may not open its folder.`);
  });
  return diskFile(path, type);
}

/** What went wrong, as the composer says it. */
export const fileError = (cause: unknown) =>
  cause instanceof Error ? cause.message : String(cause);

export async function pickComposerFiles(
  images: FileInput,
  limits: FileLimits = OWN_FILES,
  existing: Iterable<Attached> = [],
): Promise<{ files: Attached[]; error: string }> {
  if (typeof images === "boolean") return { files: await pickFromPanel(images, limits), error: "" };

  const { uris = [], mimeTypes = [], files } = images;
  const kept = [...existing];
  const result: Attached[] = [];
  const errors = new Set<string>();
  const failed = (cause: unknown) => {
    if (errors.size < 3) errors.add(fileError(cause));
    else errors.add("Some other files could not be attached.");
  };
  const full = () => {
    if (kept.length + result.length < limits.files) return false;
    failed(`Attach at most ${limits.files} files.`);
    return true;
  };

  for (const { data, name, mime } of files) {
    if (full()) break;
    try {
      if (!data.length)
        throw new Error(
          `"${fileName(name)}" is empty or too large to paste. Attach it with the + button instead.`,
        );
      validateFiles([...kept, ...result, { name, size: data.length }], limits);
      result.push(new File([data], name, { type: mime }));
    } catch (cause) {
      failed(cause);
    }
  }
  for (const [index, uri] of uris.entries()) {
    if (webAddress(uri)) continue;
    if (full()) break;
    try {
      const file = await localFile(uri, mimeTypes[index] ?? "");
      validateFiles([...kept, ...result, file], limits);
      result.push(file);
    } catch (cause) {
      failed(cause);
    }
  }
  return { files: result, error: [...errors].join("\n") };
}

async function pickFromPanel(images: boolean, limits: FileLimits): Promise<Attached[]> {
  if (images)
    return (
      await Picker.pickImages({ multiple: true, limit: limits.files, maxDimension: 2048 })
    ).map((picked) => picked.file);
  if (platform.os === "macos" && limits.each === undefined) return filePanel.pick(limits.files);
  const maxSize = limits.each ?? PICKED_FILE_BYTES;
  return (await Picker.pickFiles({ multiple: true, limit: limits.files, maxSize })).map(
    (picked) => {
      if (!picked.file || picked.status === "tooLarge")
        throw new Error(`Each attachment must be at most ${maxSize / 1024 / 1024} MiB.`);
      return picked.file;
    },
  );
}
