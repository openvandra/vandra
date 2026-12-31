import { expect, test } from "nsh/test";
import {
  type TerminalChannel,
  type TerminalScreen,
  type TerminalState,
  TerminalStream,
  type TerminalStreamOptions,
} from "./terminal-stream.ts";

const tick = () => new Promise<void>((resolve) => setTimeout(resolve, 25));
function fixture(
  options: TerminalStreamOptions = {},
  hooks: { onWrite?: (data: string, stream: TerminalStream) => void } = {},
) {
  let receive!: (screen: TerminalScreen) => void;
  let reject!: (error: Error) => void;
  let end = 0;
  const sent: Parameters<TerminalChannel["send"]>[0][] = [];
  const states: TerminalState[] = [];
  const uploads: Blob[] = [];
  let text = "",
    resets = 0,
    focus = 0;
  let uploadImpl: (file: Blob) => Promise<string> = async (file) => {
    uploads.push(file);
    return `upload/blob-${uploads.length}`;
  };
  const channel: TerminalChannel = {
    next: () =>
      new Promise((resolve, fail) => {
        receive = resolve;
        reject = fail;
      }),
    send: async (action) => {
      sent.push(action);
    },
    upload: (file) => uploadImpl(file),
    end: () => {
      end++;
      reject?.(new Error("Closed"));
    },
  };
  const stream = new TerminalStream(
    {
      write: (data) => {
        text += data;
        hooks.onWrite?.(data, stream);
      },
      reset: () => {
        resets++;
        text = "";
      },
      focus: () => {
        focus++;
      },
    },
    (state) => states.push(state),
    undefined,
    options,
  );
  const screen = (data: number[], extra: Partial<TerminalScreen> = {}) =>
    receive({
      data: new Uint8Array(data),
      running: true,
      restart: false,
      shell: "synthetic",
      cols: 0,
      rows: 0,
      leader: false,
      reason: "",
      ...extra,
    } as TerminalScreen);
  return {
    stream,
    channel,
    screen,
    sent,
    states,
    uploads,
    setUpload: (fn: (file: Blob) => Promise<string>) => {
      uploadImpl = fn;
    },
    text: () => text,
    resets: () => resets,
    focus: () => focus,
    ended: () => end,
  };
}

test("terminal decodes split UTF-8, resets replay, and gates input on Node running state", async () => {
  const f = fixture();
  f.stream.resize(120, 40);
  const done = f.stream.connect(async () => f.channel);
  await tick();
  f.stream.input("ignored");
  expect(f.sent.length).toBe(0);
  f.screen([0xe4, 0xb8]);
  await tick();
  f.screen([0xad]);
  await tick();
  expect(f.text()).toBe("中");
  expect(f.focus()).toBe(1);
  expect(f.sent[0]).toEqual({ case: "size", value: { cols: 120, rows: 40 } });
  f.stream.input("echo synthetic\r");
  await tick();
  expect(f.sent[1]!.case).toBe("data");
  f.screen([65], { restart: true, running: false });
  await tick();
  expect(f.resets()).toBe(1);
  expect(f.text()).toBe("A");
  const count = f.sent.length;
  f.stream.input("ignored");
  expect(f.sent.length).toBe(count);
  expect(f.states.at(-1)?.phase).toBe("closed");
  f.stream.close();
  await done;
});

test("terminal bounds blocked input and abandons rather than dropping accepted bytes", async () => {
  const f = fixture();
  let finish!: () => void;
  f.channel.send = () =>
    new Promise<void>((resolve) => {
      finish = resolve;
    });
  const done = f.stream.connect(async () => f.channel);
  await tick();
  f.screen([]);
  await tick();
  for (let i = 0; i < 33; i++) f.stream.input("x");
  expect(f.states.at(-1)?.phase).toBe("error");
  expect(f.ended()).toBe(1);
  finish();
  await done;
});

test("terminal discards a late connection and rejects oversized screens", async () => {
  const f = fixture();
  let resolve!: (channel: TerminalChannel) => void;
  const late = f.stream.connect(
    () =>
      new Promise((done) => {
        resolve = done;
      }),
  );
  f.stream.close();
  resolve(f.channel);
  await late;
  expect(f.ended()).toBe(1);
  const g = fixture();
  const done = g.stream.connect(async () => g.channel);
  await tick();
  g.screen(new Array(65537).fill(65));
  await done;
  expect(g.text()).toBe("");
  expect(g.states.at(-1)?.phase).toBe("error");
});

test("live terminal mirrors authoritative non-leader grid without echoing resize and preserves preferred grid on facts", async () => {
  const order: string[] = [];
  const f = fixture(
    {
      native: true,
      canObserve: true,
      initialSize: true,
      openedSize: { cols: 80, rows: 24 },
      onServerSize: async (size, leader) => {
        order.push(`size:${size.cols}x${size.rows}:${leader}`);
      },
    },
    {
      onWrite: (data) => {
        order.push(`write:${data}`);
      },
    },
  );
  f.stream.resize(80, 24);
  const done = f.stream.connect(async () => f.channel);
  await tick();
  f.screen([72, 105], { cols: 140, rows: 45, leader: false, restart: true });
  await tick();
  // Authoritative server grid is applied before subsequent data writes.
  expect(order).toEqual(["size:140x45:false", "write:Hi"]);
  expect(f.stream.lockedSize).toEqual({ cols: 140, rows: 45 });
  expect(f.focus()).toBe(0);
  // Layout resizes while mirroring a non-leader grid must not echo size back.
  f.stream.resize(140, 45);
  await tick();
  expect(f.sent).toEqual([]);
  // Display facts while non-leader keep cols/rows at 0 so preferred grid is preserved.
  const display = { fg: "#ededed", bg: "#141414", cursor: "#ededed", cellWidth: 8, cellHeight: 18 };
  f.stream.facts(display);
  await tick();
  expect(f.sent[0]).toEqual({ case: "facts", value: { display, cols: 0, rows: 0 } });
  // Promoting to leader unlocks the grid and restores preferred grid in facts.
  f.screen([], { cols: 80, rows: 24, leader: true });
  await tick();
  expect(f.stream.lockedSize).toBeNull();
  f.stream.facts(display);
  await tick();
  expect(f.sent[1]).toEqual({ case: "facts", value: { display, cols: 80, rows: 24 } });
  // Explicit user-initiated resize while non-leader unlocks and claims size.
  f.screen([], { cols: 120, rows: 40, leader: false });
  await tick();
  expect(f.stream.lockedSize).toEqual({ cols: 120, rows: 40 });
  // Becoming leader at the previous leader's dimensions pushes our preferred size.
  f.screen([], { cols: 120, rows: 40, leader: true });
  await tick();
  expect(f.stream.lockedSize).toBeNull();
  expect(f.sent[2]).toEqual({ case: "size", value: { cols: 80, rows: 24 } });
  // Explicit user-initiated resize while non-leader unlocks and claims new size.
  f.screen([], { cols: 120, rows: 40, leader: false });
  await tick();
  expect(f.stream.lockedSize).toEqual({ cols: 120, rows: 40 });
  f.stream.resize(100, 30, { userInitiated: true });
  await tick();
  expect(f.stream.lockedSize).toBeNull();
  expect(f.sent[3]).toEqual({ case: "size", value: { cols: 100, rows: 30 } });
  f.stream.close();
  await done;
});

test("live terminal routes emulator query replies to automatic, drops focus reports, and gates observe mode", async () => {
  const f = fixture(
    { native: true, canObserve: true, initialSize: true, openedSize: { cols: 80, rows: 24 } },
    {
      onWrite: (_data, stream) => {
        // Simulated synchronous DA1 reply emitted by VtEmulator during write().
        stream.input("\x1b[?62;22c");
      },
    },
  );
  f.stream.resize(80, 24);
  const done = f.stream.connect(async () => f.channel);
  await tick();
  f.screen([65], { cols: 80, rows: 24, leader: true });
  await tick();
  // Focus reports emitted as automatic replies must not be forwarded.
  f.stream.input("\x1b[I");
  f.stream.input("\x1b[O");
  f.stream.input("ls\r");
  await tick();
  expect(f.sent.map((a) => a.case)).toEqual(["automatic", "data"]);
  expect(new TextDecoder().decode(f.sent[0]!.value as Uint8Array)).toBe("\x1b[?62;22c");
  expect(new TextDecoder().decode(f.sent[1]!.value as Uint8Array)).toBe("ls\r");
  f.stream.close();
  await done;

  // Observe mode blocks all writes, resizes, focus, facts, stop, and put.
  const obs = fixture({ native: true, canObserve: true, observe: true });
  const obsDone = obs.stream.connect(async () => obs.channel);
  await tick();
  obs.screen([65], { cols: 100, rows: 30, leader: false });
  await tick();
  obs.stream.input("blocked");
  obs.stream.resize(80, 24, { userInitiated: true });
  obs.stream.focus(true);
  obs.stream.facts({
    fg: "#171717",
    bg: "#ffffff",
    cursor: "#171717",
    cellWidth: 8,
    cellHeight: 18,
  });
  obs.stream.stop();
  obs.stream.putFiles([{ file: new Blob(["x"]), name: "a.txt" }]);
  await tick();
  expect(obs.sent).toEqual([]);
  expect(obs.focus()).toBe(0);
  obs.stream.close();
  await obsDone;
});

test("live terminal handles touch typing/release, ordered file paste, rollback on paste failure, and native exit", async () => {
  const f = fixture({
    native: true,
    canObserve: true,
    touchFirst: true,
    initialSize: true,
    openedSize: { cols: 48, rows: 20 },
  });
  f.stream.resize(48, 20);
  const done = f.stream.connect(async () => f.channel);
  await tick();
  f.screen([], { cols: 48, rows: 20, leader: true });
  await tick();
  expect(f.focus()).toBe(0);
  // Touch typing claims size with typing: true, and blur sends release + focus false.
  f.stream.input("a");
  await tick();
  expect(f.sent[0]).toEqual({ case: "size", value: { cols: 48, rows: 20, typing: true } });
  expect(f.sent[1]!.case).toBe("data");
  f.stream.focus(false);
  await tick();
  expect(f.sent[2]).toEqual({ case: "release", value: true });
  expect(f.sent[3]).toEqual({ case: "focus", value: false });

  // Ordered putFiles: keystrokes typed during upload wait behind put.
  let finishUpload!: (blob: string) => void;
  f.setUpload(
    () =>
      new Promise<string>((resolve) => {
        finishUpload = resolve;
      }),
  );
  f.stream.putFiles([{ file: new Blob(["img"]), name: "shot.png", type: "image/png" }]);
  f.stream.input("\r");
  await tick();
  // Touch typing claims size right away, while Enter stays queued behind the upload.
  expect(f.sent[4]).toEqual({ case: "size", value: { cols: 48, rows: 20, typing: true } });
  expect(f.sent.length).toBe(5);
  finishUpload("upload/abc");
  await tick();
  expect(f.sent[5]).toEqual({ case: "put", value: { blob: "upload/abc", name: "shot.png" } });
  expect(f.sent[6]!.case).toBe("data");

  // Paste upload failure clears queued Enter so it never submits without the file path.
  const notices: unknown[] = [];
  f.setUpload(async () => {
    throw new Error("upload failed");
  });
  f.stream.putFiles([{ file: new Blob(["bad"]), name: "bad.png" }], (n) => notices.push(n));
  f.stream.input("\r");
  await tick();
  expect(notices).toEqual([{ key: "error", message: "upload failed" }]);
  expect(f.sent.length).toBe(7);

  // Native terminal closes cleanly on running: false and records structured exit metadata.
  f.screen([], { running: false, reason: "signaled", signal: 15 });
  await done;
  expect(f.ended()).toBe(1);
  expect(f.states.at(-1)).toMatchObject({
    phase: "closed",
    reason: "signaled",
    signal: 15,
  });
});
