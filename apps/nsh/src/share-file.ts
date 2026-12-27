// biome-ignore lint/style/useNodejsImportProtocol: NSH exposes this native module without the Node prefix.
import { mkdir, readdir, rmdir, unlink, writeFile } from "fs/promises";
import { platform } from "nsh";
import { Share } from "nsh-extra";
import { fileName, MAX_FILE_BYTES } from "./client/files.ts";

// Only this directory is granted to the file and sharing APIs.
// biome-ignore lint/suspicious/noTemplateCurlyInString: NSH resolves its private data root.
const directory = "${dataDir}/shared-files";
const KEPT = 5;
const LIFETIME_MS = 60 * 60 * 1000;

let sharing = false;
let swept = Promise.resolve();

export async function shareFile(file: { name: string; data: Uint8Array }) {
  if (sharing) throw new Error("Finish sharing the current file first.");
  fileName(file.name);
  if (file.data.length > MAX_FILE_BYTES) throw new Error("Downloads are limited to 8 MiB.");
  sharing = true;
  try {
    if (!(await Share.available())) throw new Error("Sharing is unavailable on this device.");
    if (platform.os === "android") await shareKept(file);
    else await shareOnce(file);
  } finally {
    sharing = false;
  }
}

// One staged file at a time, gone once the sheet closes or, after a crash, at
// the next share.
async function shareOnce(file: { name: string; data: Uint8Array }) {
  const path = `${directory}/${file.name}`;
  try {
    await mkdir(directory, { recursive: true });
    for (const name of await readdir(directory)) await unlink(`${directory}/${name}`);
    await writeFile(path, file.data);
    await Share.show({ title: file.name, files: [path] });
  } finally {
    await unlink(path).catch(() => {});
  }
}

// Android answers once an app is chosen, before that app opens the file, and
// what the app may read is a path. So each share has a path of its own, never
// used again, that stays for a while.
async function shareKept(file: { name: string; data: Uint8Array }) {
  const id = Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) =>
    b.toString(16).padStart(2, "0"),
  ).join("");
  const own = `${directory}/${Date.now()}-${id}`;
  await swept;
  await sweep(KEPT - 1);
  try {
    await mkdir(own);
    await writeFile(`${own}/${file.name}`, file.data);
    // A choice NSH hears of late is answered as dismissed, so that keeps the
    // file too.
    await Share.show({ title: file.name, files: [`${own}/${file.name}`] });
  } catch (error) {
    await remove(own).catch(() => {});
    throw error;
  }
}

// Called when the app starts; a share clears up before itself.
export function sweepShares(): Promise<void> {
  if (platform.os === "android" && !sharing) swept = sweep(KEPT).catch(() => {});
  return swept;
}

async function sweep(keep: number) {
  await mkdir(directory, { recursive: true });
  const now = Date.now();
  const shares = (await readdir(directory))
    .map((name) => ({ name, at: Number(/^(\d+)-[0-9a-f]{32}$/.exec(name)?.[1] ?? 0) }))
    .sort((a, b) => b.at - a.at);
  for (const [index, { name, at }] of shares.entries()) {
    const path = `${directory}/${name}`;
    if (!at) await unlink(path);
    // A time ahead of the clock is one the clock was set back from.
    else if (index >= keep || Math.abs(now - at) > LIFETIME_MS) await remove(path);
  }
}

async function remove(share: string) {
  for (const name of await readdir(share)) await unlink(`${share}/${name}`);
  await rmdir(share);
}
