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

export interface ShareOps {
  os: string;
  available: () => Promise<boolean>;
  show: (options: { title: string; files: string[] }) => Promise<unknown>;
  mkdir: (path: string, options?: { recursive?: boolean }) => Promise<unknown>;
  readdir: (path: string) => Promise<string[]>;
  unlink: (path: string) => Promise<unknown>;
  rmdir: (path: string) => Promise<unknown>;
  writeFile: (path: string, data: Uint8Array) => Promise<unknown>;
  randomHex: () => string;
  now: () => number;
}

const defaultOps: ShareOps = {
  get os() {
    return platform.os;
  },
  available: () => Share.available(),
  show: (options) => Share.show(options),
  mkdir,
  readdir,
  unlink,
  rmdir,
  writeFile,
  randomHex: () =>
    Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) =>
      b.toString(16).padStart(2, "0"),
    ).join(""),
  now: () => Date.now(),
};

export function createFileSharer(ops: ShareOps = defaultOps) {
  let sharing = false;
  let swept = Promise.resolve();

  const remove = async (share: string) => {
    for (const name of await ops.readdir(share)) await ops.unlink(`${share}/${name}`);
    await ops.rmdir(share);
  };

  const sweep = async (keep: number) => {
    await ops.mkdir(directory, { recursive: true });
    const now = ops.now();
    const shares = (await ops.readdir(directory))
      .map((name) => ({ name, at: Number(/^(\d+)-[0-9a-f]{32}$/.exec(name)?.[1] ?? 0) }))
      .sort((a, b) => b.at - a.at);
    for (const [index, { name, at }] of shares.entries()) {
      const path = `${directory}/${name}`;
      if (!at) await ops.unlink(path);
      // A time ahead of the clock is one the clock was set back from.
      else if (index >= keep || Math.abs(now - at) > LIFETIME_MS) await remove(path);
    }
  };

  // One staged file at a time, gone once the sheet closes or, after a crash, at
  // the next share.
  const shareOnce = async (
    file: { name: string; data: Uint8Array },
    current: () => boolean,
  ): Promise<boolean | undefined> => {
    const path = `${directory}/${file.name}`;
    try {
      await ops.mkdir(directory, { recursive: true });
      for (const name of await ops.readdir(directory)) await ops.unlink(`${directory}/${name}`);
      if (!current()) return undefined;
      await ops.writeFile(path, file.data);
      if (!current()) return undefined;
      await ops.show({ title: file.name, files: [path] });
      return true;
    } finally {
      await ops.unlink(path).catch(() => {});
    }
  };

  // Android answers once an app is chosen, before that app opens the file, and
  // what the app may read is a path. So each share has a path of its own, never
  // used again, that stays for a while.
  const shareKept = async (
    file: { name: string; data: Uint8Array },
    current: () => boolean,
  ): Promise<boolean | undefined> => {
    const own = `${directory}/${ops.now()}-${ops.randomHex()}`;
    await swept;
    if (!current()) return undefined;
    await sweep(KEPT - 1);
    if (!current()) return undefined;
    let shown = false;
    try {
      await ops.mkdir(own);
      if (!current()) return undefined;
      await ops.writeFile(`${own}/${file.name}`, file.data);
      if (!current()) return undefined;
      shown = true;
      // A choice NSH hears of late is answered as dismissed, so that keeps the
      // file too.
      await ops.show({ title: file.name, files: [`${own}/${file.name}`] });
      return true;
    } catch (error) {
      await remove(own).catch(() => {});
      throw error;
    } finally {
      if (!shown) await remove(own).catch(() => {});
    }
  };

  return {
    async shareFile(
      file: { name: string; data: Uint8Array },
      current: () => boolean = () => true,
    ): Promise<boolean | undefined> {
      if (!current()) return undefined;
      if (sharing) throw new Error("Finish sharing the current file first.");
      fileName(file.name);
      if (file.data.length > MAX_FILE_BYTES) throw new Error("Downloads are limited to 8 MiB.");
      sharing = true;
      try {
        if (!(await ops.available())) throw new Error("Sharing is unavailable on this device.");
        if (!current()) return undefined;
        if (ops.os === "android") return await shareKept(file, current);
        return await shareOnce(file, current);
      } finally {
        sharing = false;
      }
    },

    // Called when the app starts; a share clears up before itself.
    sweepShares(): Promise<void> {
      if (ops.os === "android" && !sharing) swept = sweep(KEPT).catch(() => {});
      return swept;
    },
  };
}

const defaultSharer = createFileSharer();

export function shareFile(
  file: { name: string; data: Uint8Array },
  current: () => boolean = () => true,
) {
  return defaultSharer.shareFile(file, current);
}

export function sweepShares(): Promise<void> {
  return defaultSharer.sweepShares();
}
