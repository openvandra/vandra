import { expect, test } from "nsh/test";
import { createAttachmentPreviewController } from "./attachment-preview-controller.ts";
import { CancelledError } from "./client/timeout.ts";
import { MAX_ATTACHMENT_PREVIEW_BYTES } from "./views/attachmentPreview.ts";

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

const enc = (text: string) => new TextEncoder().encode(text);

test("preview controller rejects oversize and unsupported files before reading bytes", async () => {
  const controller = createAttachmentPreviewController();
  let reads = 0;

  controller.open({
    file: {
      blob: "image/s/shown/t/0",
      name: "huge.log",
      mediaType: "text/plain",
      size: MAX_ATTACHMENT_PREVIEW_BYTES + 1,
    },
    scope: "net/node/s",
    read: async () => {
      reads++;
      return enc("ignored");
    },
  });
  expect(controller.state().status).toBe("unsupported");
  expect(
    controller.state().status === "unsupported"
      ? (controller.state() as { reason: string }).reason
      : "",
  ).toBe("too-large");
  expect(reads).toBe(0);

  controller.open({
    file: {
      blob: "image/s/shown/t/1",
      name: "archive.zip",
      mediaType: "application/zip",
      size: 64,
    },
    scope: "net/node/s",
    read: async () => {
      reads++;
      return enc("ignored");
    },
  });
  expect(controller.state().status).toBe("unsupported");
  expect(reads).toBe(0);
});

test("preview controller aborts superseded reads and drops state on close", async () => {
  const controller = createAttachmentPreviewController();
  const firstRead = deferred<Uint8Array>();
  let firstAborted = false;

  controller.open({
    file: { blob: "image/s/shown/t/0", name: "first.md", mediaType: "text/markdown", size: 12 },
    scope: "net/node/s",
    read: (_max, signal) => {
      signal.addEventListener("abort", () => {
        firstAborted = true;
      });
      return firstRead.promise;
    },
  });
  expect(controller.state().status).toBe("loading");

  controller.open({
    file: { blob: "image/s/shown/t/1", name: "second.ts", mediaType: "text/plain", size: 12 },
    scope: "net/node/s",
    read: async () => enc("const x = 1;"),
  });
  expect(firstAborted).toBe(true);

  await Promise.resolve();
  await Promise.resolve();
  // Late resolution of first read must not overwrite second preview.
  firstRead.resolve(enc("# stale"));
  await Promise.resolve();

  const ready = controller.state();
  expect(ready.status).toBe("ready");
  if (ready.status === "ready") {
    expect(ready.request.file.name).toBe("second.ts");
    expect(ready.content).toEqual({
      kind: "code",
      text: "const x = 1;",
      language: "ts",
      defaultFormatted: false,
    });
  }

  controller.close();
  expect(controller.state()).toEqual({ status: "closed" });
  expect(controller.currentRequest()).toBeUndefined();
});

test("preview exits loading on current CancelledError and ignores superseded cancel", async () => {
  const controller = createAttachmentPreviewController();
  let attempt = 0;

  controller.open({
    file: { blob: "image/s/shown/t/0", name: "notes.txt", mediaType: "text/plain", size: 5 },
    scope: "net/node/s",
    read: async () => {
      attempt++;
      if (attempt === 1) throw new CancelledError("Download cancelled.");
      return enc("hello");
    },
  });
  await Promise.resolve();
  await Promise.resolve();

  // Active read cancelled by transport/client must exit loading into error, not hang.
  expect(controller.state()).toMatchObject({
    status: "error",
    message: "Download cancelled.",
  });

  controller.retry();
  await Promise.resolve();
  await Promise.resolve();

  const ready = controller.state();
  expect(ready.status).toBe("ready");
  if (ready.status === "ready") {
    expect(ready.content).toEqual({ kind: "text", text: "hello" });
  }

  // Closing during a subsequent loading read ignores its cancellation and stays closed.
  let rejectPending!: (cause: unknown) => void;
  controller.open({
    file: { blob: "image/s/shown/t/2", name: "slow.txt", mediaType: "text/plain", size: 5 },
    scope: "net/node/s",
    read: (_max, signal) =>
      new Promise((_, reject) => {
        rejectPending = reject;
        signal.addEventListener("abort", () => reject(new CancelledError("Download cancelled.")));
      }),
  });
  controller.close();
  rejectPending(new Error("late failure"));
  await Promise.resolve();
  expect(controller.state()).toEqual({ status: "closed" });
});
