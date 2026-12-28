import { expect, test } from "nsh/test";
import {
  type TerminalChannel,
  type TerminalScreen,
  type TerminalState,
  TerminalStream,
} from "./terminal-stream.ts";

const tick = () => new Promise<void>((resolve) => setTimeout(resolve, 25));
function fixture() {
  let receive!: (screen: TerminalScreen) => void;
  let reject!: (error: Error) => void;
  let end = 0;
  const sent: Parameters<TerminalChannel["send"]>[0][] = [];
  const states: TerminalState[] = [];
  let text = "",
    resets = 0,
    focus = 0;
  const channel: TerminalChannel = {
    next: () =>
      new Promise((resolve, fail) => {
        receive = resolve;
        reject = fail;
      }),
    send: async (action) => {
      sent.push(action);
    },
    upload: async () => "upload/test",
    end: () => {
      end++;
      reject?.(new Error("Closed"));
    },
  };
  const stream = new TerminalStream(
    {
      write: (data) => {
        text += data;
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
  );
  const screen = (data: number[], extra: Partial<TerminalScreen> = {}) =>
    receive({
      data: new Uint8Array(data),
      running: true,
      restart: false,
      shell: "synthetic",
      ...extra,
    } as TerminalScreen);
  return {
    stream,
    channel,
    screen,
    sent,
    states,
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
  expect(f.sent[1].case).toBe("data");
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
