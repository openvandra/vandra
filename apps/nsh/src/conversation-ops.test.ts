import { expect, test } from "nsh/test";
import { HELD_FILE_BYTES } from "./client/files.ts";
import { conversationOps } from "./conversation-ops.ts";

test("conversationOps isolates pending state, upload progress, and late errors across session switches", () => {
  let scope = "net/node/a";
  const ops = conversationOps(
    () => scope,
    () => false,
  );

  // Start a send + large upload on session A.
  ops.pending.set(true);
  const largeFile = { id: "f1", name: "video.bin", size: HELD_FILE_BYTES + 1024 } as never;
  const { upload, done } = ops.uploading.start([largeFile]);
  upload.sent("video.bin", 0.5);
  expect(ops.pending()).toBe(true);
  expect(ops.uploading.shown()?.percent).toBe(50);

  // Switch to session B: B is neither busy nor showing A's upload progress.
  scope = "net/node/b";
  expect(ops.pending()).toBe(false);
  expect(ops.uploading.shown()).toBeUndefined();

  // Start an action token on B (e.g. fork).
  const tokenB = ops.begin();
  expect(ops.pending()).toBe(true);

  // Session A's send fails late while viewing B: B gets no error and remains busy.
  done();
  ops.error.set("Send failed on A");
  ops.pending.set(false);
  expect(ops.error()).toBe("");
  expect(ops.pending()).toBe(true);

  // Switching back to A shows A is no longer busy and has no upload bar.
  scope = "net/node/a";
  expect(ops.pending()).toBe(false);
  expect(ops.uploading.shown()).toBeUndefined();

  // Finishing B's own token unlocks B cleanly.
  scope = "net/node/b";
  expect(ops.pending()).toBe(true);
  ops.end(tokenB);
  expect(ops.pending()).toBe(false);
});
