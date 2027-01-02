import { expect, test } from "nsh/test";
import { createAttachmentDownloads } from "./attachment-downloads.ts";
import { CancelledError } from "./client/timeout.ts";
import { createFileSharer } from "./share-file.ts";

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

test("prevents concurrent downloads and save conflicts across scopes", async () => {
  const readGate = deferred<{ name: string; data: Uint8Array }>();
  const saveGate = deferred<boolean>();
  let reads = 0;
  let saves = 0;

  const downloads = createAttachmentDownloads(async () => {
    saves++;
    return saveGate.promise;
  });

  const first = downloads.start({
    scope: "net/node/s1",
    blob: "image/s1/shown/t1/0",
    isCurrent: () => true,
    read: () => {
      reads++;
      return readGate.promise;
    },
  });

  expect(downloads.busy()).toBe(true);
  expect(downloads.state("net/node/s1", "image/s1/shown/t1/0")).toEqual({
    status: "downloading",
  });

  // Duplicate click while downloading does not start a second read or record an error.
  const duplicateDuringRead = await downloads.start({
    scope: "net/node/s1",
    blob: "image/s1/shown/t1/0",
    isCurrent: () => true,
    read: () => {
      reads++;
      return Promise.resolve({ name: "a.txt", data: new Uint8Array([1]) });
    },
  });
  expect(duplicateDuringRead).toEqual({ status: "busy" });
  expect(reads).toBe(1);

  readGate.resolve({ name: "a.txt", data: new Uint8Array([1, 2, 3]) });
  await Promise.resolve();
  await Promise.resolve();
  expect(downloads.state("net/node/s1", "image/s1/shown/t1/0")).toEqual({ status: "saving" });
  expect(saves).toBe(1);

  // Clicking another file (including from a guest or switched session) while NSSavePanel
  // is open must never race into "Finish saving the current file first.".
  const conflictOtherSession = await downloads.start({
    scope: "guest:share-1",
    blob: "image/s2/shown/t1/0",
    isCurrent: () => true,
    read: () => {
      reads++;
      return Promise.resolve({ name: "b.txt", data: new Uint8Array([4]) });
    },
  });
  expect(conflictOtherSession).toEqual({ status: "busy" });
  expect(reads).toBe(1);
  expect(saves).toBe(1);
  expect(downloads.state("guest:share-1", "image/s2/shown/t1/0")).toEqual({ status: "idle" });

  // Finishing the active save releases the lock with no error.
  saveGate.resolve(true);
  expect(await first).toEqual({ status: "saved" });
  expect(downloads.busy()).toBe(false);
  expect(downloads.state("net/node/s1", "image/s1/shown/t1/0")).toEqual({ status: "idle" });
});

test("cancelling the save dialog clears prior errors cleanly", async () => {
  let shouldFail = true;
  const downloads = createAttachmentDownloads(async () => {
    if (shouldFail) throw new Error("The selected file could not be saved.");
    return false;
  });

  const failed = await downloads.start({
    scope: "net/node/s1",
    blob: "image/s1/shown/t1/0",
    isCurrent: () => true,
    read: async () => ({ name: "notes.txt", data: new Uint8Array([65]) }),
  });
  expect(failed).toEqual({ status: "error", message: "The selected file could not be saved." });
  expect(downloads.state("net/node/s1", "image/s1/shown/t1/0")).toEqual({
    status: "error",
    message: "The selected file could not be saved.",
  });

  // Retrying and cancelling the OS save panel leaves the item clean (idle).
  shouldFail = false;
  const cancelled = await downloads.start({
    scope: "net/node/s1",
    blob: "image/s1/shown/t1/0",
    isCurrent: () => true,
    read: async () => ({ name: "notes.txt", data: new Uint8Array([65]) }),
  });
  expect(cancelled).toEqual({ status: "cancelled" });
  expect(downloads.state("net/node/s1", "image/s1/shown/t1/0")).toEqual({ status: "idle" });
});

test("switching sessions aborts in-flight download without opening save dialog", async () => {
  let aborted = false;
  let saveCalled = false;
  let activeScope = "net/node/s1";

  const downloads = createAttachmentDownloads(async () => {
    saveCalled = true;
    return true;
  });

  const work = downloads.start({
    scope: "net/node/s1",
    blob: "image/s1/shown/t1/0",
    isCurrent: () => activeScope === "net/node/s1",
    read: (signal) =>
      new Promise((_, reject) => {
        signal.addEventListener("abort", () => {
          aborted = true;
          reject(new CancelledError("Download cancelled."));
        });
      }),
  });

  activeScope = "net/node/s2";
  downloads.clearScope("net/node/s1");

  expect(aborted).toBe(true);
  expect(await work).toEqual({ status: "stale" });
  expect(saveCalled).toBe(false);
  expect(downloads.busy()).toBe(false);
  expect(downloads.state("net/node/s1", "image/s1/shown/t1/0")).toEqual({ status: "idle" });
  expect(downloads.state("net/node/s2", "image/s1/shown/t1/0")).toEqual({ status: "idle" });
});

test("late save-panel failure after switching away or unmounting guest does not leak", async () => {
  const saveGate = deferred<boolean>();
  let mounted = true;
  const downloads = createAttachmentDownloads(() => saveGate.promise);

  const work = downloads.start({
    scope: "guest:share-1",
    blob: "image/shared/shown/t1/0",
    isCurrent: () => mounted,
    read: async () => ({ name: "report.md", data: new Uint8Array([35, 32, 72, 105]) }),
  });

  await Promise.resolve();
  await Promise.resolve();
  expect(downloads.state("guest:share-1", "image/shared/shown/t1/0")).toEqual({
    status: "saving",
  });

  mounted = false;
  downloads.clearScope("guest:share-1");
  // Save dialog stays locked until it finishes.
  expect(downloads.busy()).toBe(true);

  saveGate.reject(new Error("The save dialog timed out."));
  expect(await work).toEqual({ status: "stale" });
  expect(downloads.busy()).toBe(false);
  expect(downloads.state("guest:share-1", "image/shared/shown/t1/0")).toEqual({ status: "idle" });
});

test("revoking with selected unchanged aborts before save dialog and clearError resets", async () => {
  let authorized = true;
  let dialogOpened = false;
  const downloads = createAttachmentDownloads(async (_file, current) => {
    // Simulate async encoding/staging before OS dialog opens.
    await Promise.resolve();
    if (!current()) return undefined;
    dialogOpened = true;
    return true;
  });

  const revoked = downloads.start({
    scope: "net/node/s1",
    blob: "image/s1/shown/t1/0",
    isCurrent: () => authorized,
    read: async () => {
      authorized = false;
      return { name: "notes.txt", data: new Uint8Array([1, 2, 3]) };
    },
  });
  expect(await revoked).toEqual({ status: "stale" });
  expect(dialogOpened).toBe(false);
  expect(downloads.busy()).toBe(false);
  expect(downloads.state("net/node/s1", "image/s1/shown/t1/0")).toEqual({ status: "idle" });

  // Independent real failure can be cleared explicitly via clearError.
  authorized = true;
  const failed = await downloads.start({
    scope: "net/node/s1",
    blob: "image/s1/turn/0",
    isCurrent: () => authorized,
    read: async () => {
      throw new Error("The Node is disconnected.");
    },
  });
  expect(failed).toEqual({ status: "error", message: "The Node is disconnected." });
  expect(downloads.state("net/node/s1", "image/s1/turn/0")).toEqual({
    status: "error",
    message: "The Node is disconnected.",
  });
  downloads.clearError("net/node/s1", "image/s1/turn/0");
  expect(downloads.state("net/node/s1", "image/s1/turn/0")).toEqual({ status: "idle" });
});

test("mobile shareFile rechecks current after staging, cleans up, and locks while open", async () => {
  for (const os of ["ios", "android"] as const) {
    const files = new Set<string>();
    const dirs = new Set<string>();
    let shown = 0;
    let current = true;

    const sharer = createFileSharer({
      os,
      available: async () => true,
      show: async () => {
        shown++;
      },
      mkdir: async (path) => {
        dirs.add(path);
      },
      readdir: async (dir) =>
        [...files]
          .filter((p) => p.startsWith(`${dir}/`))
          .map((p) => p.slice(dir.length + 1))
          .filter((name) => !name.includes("/")),
      unlink: async (path) => {
        files.delete(path);
      },
      rmdir: async (path) => {
        dirs.delete(path);
      },
      writeFile: async (path) => {
        files.add(path);
        // Revoke right after async staging finishes, immediately before Share.show.
        current = false;
      },
      randomHex: () => "0".repeat(32),
      now: () => 1_700_000_000_000,
    });

    const result = await sharer.shareFile(
      { name: "report.txt", data: new Uint8Array([65, 66]) },
      () => current,
    );
    expect(result).toBeUndefined();
    expect(shown).toBe(0);
    expect(files.size).toBe(0);
    if (os === "android") {
      expect([...dirs].some((dir) => dir.endsWith("0".repeat(32)))).toBe(false);
    }
  }

  // Once Share.show is open, concurrent share attempts fail with the lock error until it closes.
  const openGate = deferred<void>();
  const sharer = createFileSharer({
    os: "ios",
    available: async () => true,
    show: () => openGate.promise,
    mkdir: async () => {},
    readdir: async () => [],
    unlink: async () => {},
    rmdir: async () => {},
    writeFile: async () => {},
    randomHex: () => "0".repeat(32),
    now: () => 1_700_000_000_000,
  });
  const first = sharer.shareFile({ name: "a.txt", data: new Uint8Array([1]) }, () => true);
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
  let concurrentError = "";
  try {
    await sharer.shareFile({ name: "b.txt", data: new Uint8Array([2]) }, () => true);
  } catch (cause) {
    concurrentError = cause instanceof Error ? cause.message : String(cause);
  }
  expect(concurrentError).toBe("Finish sharing the current file first.");
  openGate.resolve();
  expect(await first).toBe(true);
});
