import { expect, test } from "nsh/test";
import { AccountSwitches } from "./client/account-switches.ts";
import { HELD_FILE_BYTES } from "./client/files.ts";
import { conversationOps } from "./conversation-ops.ts";

test("a late switch outcome follows its client across pages and stays scoped", () => {
  const switches = new AccountSwitches();
  const origin = "net/node/a";
  const finish = switches.begin(origin, "Work");
  expect(new AccountSwitches().target(origin)).toBeUndefined();
  switches.prune((network, node) => network === "net" && node === "node");
  expect(switches.target(origin)).toBe("Work");
  expect(switches.target("other/node/a")).toBeUndefined();
  finish("Outcome unknown");
  expect(switches.target(origin)).toBeUndefined();
  let scope = "net/other/a";
  const ops = conversationOps(
    () => scope,
    () => false,
    switches,
  );
  expect(ops.error()).toBe("");
  ops.error.set("");
  scope = origin;
  ops.clearTransient(scope);
  expect(ops.error()).toBe("Outcome unknown");
  ops.error.set("");
  expect(ops.error()).toBe("");
  switches.begin(origin, "Work")("Rejected");
  ops.endCompact(ops.beginCompact());
  expect(ops.error()).toBe("");
});

test("a previous admission cannot finish another switch and only 64 notices survive", () => {
  const switches = new AccountSwitches();
  const scope = "net/node/a";
  const old = switches.begin(scope, "Work");
  switches.prune(() => false);
  const current = switches.begin(scope, "Work");
  old("Old error");
  expect(switches.target(scope)).toBe("Work");
  expect(switches.error(scope)).toBeUndefined();
  for (let i = 0; i < 65; i++) switches.begin(`net/node/${i}`, "Work")("Rejected");
  expect(switches.error("net/node/0")).toBeUndefined();
  expect(switches.error("net/node/1")).toBe("Rejected");
  expect(switches.target(scope)).toBe("Work");
  current();
  expect(switches.target(scope)).toBeUndefined();
  switches.prune(() => false);
  expect(switches.error("net/node/64")).toBeUndefined();
});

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
