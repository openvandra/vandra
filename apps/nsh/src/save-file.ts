import { platform } from "nsh";
import { FileSave } from "vandra-mobile";
import { encodeFile } from "./client/base64.ts";
import { fileName, MAX_FILE_BYTES } from "./client/files.ts";
import { shareFile } from "./share-file.ts";

export async function saveFile(
  file: { name: string; data: Uint8Array },
  current: () => boolean = () => true,
) {
  if (!current()) return;
  fileName(file.name);
  if (file.data.length > MAX_FILE_BYTES) throw new Error("Downloads are limited to 8 MiB.");
  if (platform.os !== "macos") return shareFile(file, current);
  const encoded = await encodeFile(file.data, current);
  if (encoded !== undefined && current()) return FileSave.save(file.name, encoded);
}
